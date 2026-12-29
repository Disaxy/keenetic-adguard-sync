package main

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
)

// Host is a device as reported by Keenetic RCI /show/ip/hotspot.
type Host struct {
	MAC        string `json:"mac"`
	IP         string `json:"ip"`
	Name       string `json:"name"`
	Registered bool   `json:"registered"`
	Active     bool   `json:"active"`
	Schedule   string `json:"schedule"`
	Interface  struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"interface"`
}

// State is what the synchronizer remembers between runs.
type State struct {
	Devices  map[string]string   `json:"devices"`  // MAC -> AdGuard client name
	IPs      map[string]string   `json:"ips"`      // MAC -> last known IP
	Managed  map[string][]string `json:"managed"`  // client name -> ids written by us
	Warnings []string            `json:"warnings"` // already logged
}

// Client is the part of an AdGuard persistent client the synchronizer owns.
type Client struct {
	Name string
	IDs  []string
}

// Change creates a client (Old == "") or renames it and replaces its ids.
type Change struct {
	Old    string
	OldIDs []string
	Client
}

type target struct {
	name  string
	group bool
	macs  []string
}

// plan computes the changes that bring AdGuard clients in line with Keenetic.
// It never deletes a client and never takes an id from a client it does not manage.
func plan(cfg Config, hosts []Host, schedules map[string]string, clients []Client, st State) ([]Change, State, []string, error) {
	var warnings []string

	targets, err := buildTargets(cfg, hosts, schedules)
	if err != nil {
		return nil, st, nil, err
	}

	ips, owner := assignIPs(hosts, st.IPs)

	byName := make(map[string]Client, len(clients))
	for _, c := range clients {
		byName[c.Name] = c
	}

	// Match targets to existing clients: group by name, device by remembered MAC, then by name.
	existing := make([]string, len(targets))
	managed := map[string]bool{}

	for i, t := range targets {
		name := t.name
		if !t.group {
			if prev, ok := st.Devices[t.macs[0]]; ok && !isGroup(cfg, prev) {
				if _, ok := byName[prev]; ok {
					name = prev
				}
			}
		}

		if _, ok := byName[name]; ok && !managed[name] {
			existing[i] = name
			managed[name] = true
		}
	}

	for name := range st.Managed {
		if _, ok := byName[name]; ok {
			managed[name] = true
		}
	}

	foreign := map[string]string{} // id -> manually maintained client
	for _, c := range clients {
		if managed[c.Name] {
			continue
		}

		for _, id := range c.IDs {
			foreign[id] = c.Name
		}
	}

	next := State{Devices: map[string]string{}, IPs: ips, Managed: maps.Clone(st.Managed), Warnings: st.Warnings}
	if next.Managed == nil {
		next.Managed = map[string][]string{}
	}

	maps.Copy(next.Devices, st.Devices)

	// keep returns ids of an existing client that we did not write and that no other device holds now.
	keep := func(name string, own []string) []string {
		var out []string
		for _, id := range byName[name].IDs {
			mac, taken := owner[id]
			if slices.Contains(st.Managed[name], id) || (taken && !slices.Contains(own, mac)) {
				continue
			}

			out = append(out, id)
		}

		return out
	}

	var changes []Change

	handled := map[string]bool{}

	for i, t := range targets {
		var desired []string
		for _, mac := range t.macs {
			ip := ips[mac]
			if ip == "" {
				if t.group {
					warnings = append(warnings, fmt.Sprintf("no known IP for %s in group %q: it gets the group rules once it comes online", mac, t.name))
				}

				continue
			}

			if holder, ok := foreign[ip]; ok {
				warnings = append(warnings, fmt.Sprintf("%s of %q (%s) is held by manual client %q: left there", ip, t.name, mac, holder))
				continue
			}

			desired = append(desired, ip)
		}

		old := existing[i]
		name := t.name

		if old != "" && old != name {
			if _, ok := byName[name]; ok {
				warnings = append(warnings, fmt.Sprintf("cannot rename %q to %q: name is taken", old, name))
				name = old
			}
		}

		if old == "" {
			if _, ok := byName[name]; ok {
				warnings = append(warnings, fmt.Sprintf("client %q is already used: %s skipped", name, strings.Join(t.macs, ", ")))
				continue
			}

			if len(desired) == 0 {
				continue
			}
		}

		var ids []string
		if old != "" {
			ids = keep(old, t.macs)
			handled[old] = true

			extra := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return slices.Contains(desired, id) })
			if t.group && len(extra) > 0 {
				warnings = append(warnings, fmt.Sprintf("client %q has ids of no registered device, kept: %s", old, strings.Join(extra, " ")))
			}
		}

		ids = sorted(append(ids, desired...))
		if len(ids) == 0 {
			// AdGuard requires an id; a MAC is inert without its own DHCP server.
			ids, desired = []string{t.macs[0]}, []string{t.macs[0]}
		}

		for _, mac := range t.macs {
			next.Devices[mac] = name
		}

		delete(next.Managed, old)
		next.Managed[name] = sorted(desired)

		if old == "" || old != name || !slices.Equal(sorted(byName[old].IDs), ids) {
			changes = append(changes, Change{Old: old, OldIDs: byName[old].IDs, Client: Client{name, ids}})
		}
	}

	// Our clients that are no longer targets give up ids now held by other devices.
	for _, name := range slices.Sorted(maps.Keys(st.Managed)) {
		c, ok := byName[name]
		if !ok || handled[name] {
			continue
		}

		var own []string
		for mac, n := range st.Devices {
			if n == name && !inGroup(targets, mac) {
				own = append(own, mac)
			}
		}

		var ids []string
		for _, id := range c.IDs {
			if mac, taken := owner[id]; !taken || slices.Contains(own, mac) {
				ids = append(ids, id)
			}
		}

		if len(ids) == len(c.IDs) {
			continue
		}

		if len(ids) == 0 {
			for mac, n := range st.Devices {
				if n == name {
					ids = []string{mac}
					break
				}
			}
		}

		if len(ids) == 0 {
			continue
		}

		next.Managed[name] = sorted(ids)
		changes = append(changes, Change{Old: name, OldIDs: c.IDs, Client: Client{name, sorted(ids)}})
	}

	return changes, next, warnings, nil
}

// buildTargets lists the clients that should exist: one per group and one per other named device.
func buildTargets(cfg Config, hosts []Host, schedules map[string]string) ([]target, error) {
	targets := make([]target, 0, len(cfg.Groups)+len(hosts))
	groupOf := map[string]int{} // schedule id -> target index
	used := map[string]bool{}

	for _, group := range cfg.Groups {
		found := false
		for id, description := range schedules {
			if description == group {
				groupOf[id], found = len(targets), true
			}
		}

		// Without the schedule, group devices would silently leave their group client.
		if !found {
			return nil, fmt.Errorf("group %q: no Keenetic schedule with this description", group)
		}

		targets = append(targets, target{name: group, group: true})
		used[group] = true
	}

	hosts = slices.Clone(hosts)
	slices.SortFunc(hosts, func(a, b Host) int { return strings.Compare(a.MAC, b.MAC) })

	for _, h := range hosts {
		if !h.Registered {
			continue
		}

		if i, ok := groupOf[h.Schedule]; ok {
			targets[i].macs = append(targets[i].macs, h.MAC)
			continue
		}

		name := strings.TrimSpace(h.Name)
		if name == "" || strings.EqualFold(name, h.MAC) || excluded(cfg, h) {
			continue
		}

		if used[name] {
			name = fmt.Sprintf("%s (%s)", name, h.MAC)
		}

		used[name] = true
		targets = append(targets, target{name: name, macs: []string{h.MAC}})
	}

	return slices.DeleteFunc(targets, func(t target) bool { return len(t.macs) == 0 }), nil
}

// assignIPs picks one IP per MAC: active devices win over inactive ones, which win over memory.
func assignIPs(hosts []Host, last map[string]string) (ips, owner map[string]string) {
	ips, owner = map[string]string{}, map[string]string{}

	claim := func(mac, ip string) {
		addr, err := netip.ParseAddr(ip)
		if err != nil || addr.IsUnspecified() || ips[mac] != "" || owner[ip] != "" {
			return
		}

		ips[mac], owner[ip] = ip, mac
	}

	for _, active := range []bool{true, false} {
		for _, h := range hosts {
			if h.Active == active {
				claim(h.MAC, h.IP)
			}
		}
	}

	for _, h := range hosts {
		claim(h.MAC, last[h.MAC])
	}

	return ips, owner
}

func excluded(cfg Config, h Host) bool {
	return slices.ContainsFunc(cfg.ExcludeSegments, func(s string) bool {
		return s == h.Interface.ID || s == h.Interface.Name || s == h.Interface.Description
	})
}

func isGroup(cfg Config, name string) bool { return slices.Contains(cfg.Groups, name) }

func inGroup(targets []target, mac string) bool {
	return slices.ContainsFunc(targets, func(t target) bool { return t.group && slices.Contains(t.macs, mac) })
}

func sorted(s []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(s)))
}
