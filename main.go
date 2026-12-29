// Command keenetic-adguard-sync mirrors Keenetic registered devices into
// AdGuard Home persistent clients.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Config is read from a JSON file; it holds the AdGuard password, so keep it 0600.
type Config struct {
	AdGuardURL      string   `json:"adguard_url"`
	Username        string   `json:"username"`
	Password        string   `json:"password"`
	RCIURL          string   `json:"rci_url"`
	StateFile       string   `json:"state_file"`
	Groups          []string `json:"groups"`
	ExcludeSegments []string `json:"exclude_segments"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "%s error: %v\n", time.Now().Format(time.RFC3339), err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("keenetic-adguard-sync", flag.ContinueOnError)
	configPath := flags.String("config", "/opt/etc/keenetic-adguard-sync/config.json", "path to the config file")
	dryRun := flags.Bool("dry-run", false, "print the difference and write nothing")

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}

		return err
	}

	cfg := Config{
		AdGuardURL: "http://127.0.0.1:3000",
		RCIURL:     "http://127.0.0.1:79/rci",
		StateFile:  "/opt/var/lib/keenetic-adguard-sync/state.json",
	}
	if err := readJSON(*configPath, &cfg); err != nil {
		return fmt.Errorf("read config: %w", err)
	}

	if !*dryRun {
		unlock, err := lock(cfg.StateFile + ".lock")
		if err != nil {
			return fmt.Errorf("lock state: %w", err)
		}
		defer unlock()
	}

	var st State
	if err := readJSON(cfg.StateFile, &st); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read state: %w", err)
	}

	api := &adguard{http: &http.Client{Timeout: 15 * time.Second}, cfg: cfg}

	var hotspot struct {
		Host []Host `json:"host"`
	}
	if err := api.getRCI("/show/ip/hotspot", &hotspot); err != nil {
		return err
	}

	if len(hotspot.Host) == 0 {
		return errors.New("keenetic returned no devices")
	}

	var rawSchedules map[string]struct {
		Description string `json:"description"`
	}
	if err := api.getRCI("/schedule", &rawSchedules); err != nil {
		return err
	}

	schedules := map[string]string{}
	for id, s := range rawSchedules {
		schedules[id] = s.Description
	}

	clients, raw, err := api.clients()
	if err != nil {
		return err
	}

	changes, next, warnings, err := plan(cfg, hotspot.Host, schedules, clients, st)
	if err != nil {
		return err
	}

	stamp := time.Now().Format(time.RFC3339) // Keenetic has no tzdata: the offset says UTC

	if *dryRun || !slices.Equal(warnings, st.Warnings) {
		for _, w := range warnings {
			_, _ = fmt.Fprintf(out, "%s warning: %s\n", stamp, w)
		}
	}

	for _, c := range changes {
		_, _ = fmt.Fprintf(out, "%s %s\n", stamp, describe(c))
	}

	if *dryRun {
		_, _ = fmt.Fprintf(out, "%s dry run: %d changes, nothing written\n", stamp, len(changes))
		return nil
	}

	if err := api.apply(changes, raw); err != nil {
		// State stays as it was: the next run recomputes from what AdGuard really has.
		return err
	}

	next.Warnings = warnings

	return writeState(cfg.StateFile, next)
}

func describe(c Change) string {
	if c.Old == "" {
		return fmt.Sprintf("add %q: %s", c.Name, strings.Join(c.IDs, " "))
	}

	line := fmt.Sprintf("update %q:", c.Old)
	if c.Old != c.Name {
		line += fmt.Sprintf(" rename to %q", c.Name)
	}

	var kept []string
	for _, id := range c.IDs {
		if slices.Contains(c.OldIDs, id) {
			kept = append(kept, id)
		} else {
			line += " +" + id
		}
	}

	for _, id := range c.OldIDs {
		if !slices.Contains(c.IDs, id) {
			line += " -" + id
		}
	}

	return line + " (kept: " + strings.Join(kept, " ") + ")"
}

type adguard struct {
	http *http.Client
	cfg  Config
}

func (a *adguard) getRCI(path string, v any) error {
	return a.do(http.MethodGet, a.cfg.RCIURL+path, false, nil, v)
}

// clients returns persistent clients and their raw JSON, so that updates send
// back every setting untouched.
func (a *adguard) clients() ([]Client, map[string]map[string]any, error) {
	var resp struct {
		Clients []map[string]any `json:"clients"`
	}
	if err := a.do(http.MethodGet, a.cfg.AdGuardURL+"/control/clients", true, nil, &resp); err != nil {
		return nil, nil, err
	}

	clients := make([]Client, 0, len(resp.Clients))
	raw := map[string]map[string]any{}

	for _, m := range resp.Clients {
		name, _ := m["name"].(string)
		list, _ := m["ids"].([]any)
		c := Client{Name: name}

		for _, v := range list {
			id, _ := v.(string)
			c.IDs = append(c.IDs, id)
		}

		clients = append(clients, c)
		raw[name] = m
	}

	return clients, raw, nil
}

// apply releases ids first, so that they can move between clients, then writes the final values.
func (a *adguard) apply(changes []Change, raw map[string]map[string]any) error {
	update := func(old, name string, ids []string) error {
		data := raw[old]
		data["name"], data["ids"] = name, ids

		body := map[string]any{"name": old, "data": data}
		if err := a.do(http.MethodPost, a.cfg.AdGuardURL+"/control/clients/update", true, body, nil); err != nil {
			return fmt.Errorf("update client %q: %w", old, err)
		}

		return nil
	}

	for i, c := range changes {
		var common []string
		for _, id := range c.OldIDs {
			if slices.Contains(c.IDs, id) {
				common = append(common, id)
			}
		}

		if c.Old == "" || len(common) == len(c.OldIDs) {
			continue
		}

		// AdGuard rejects a client without ids, so hold the place with a throwaway ClientID.
		if len(common) == 0 {
			common = []string{fmt.Sprintf("sync-tmp-%d", i)}
		}

		if err := update(c.Old, c.Old, common); err != nil {
			return err
		}
	}

	for _, c := range changes {
		if c.Old == "" {
			continue
		}

		if err := update(c.Old, c.Name, c.IDs); err != nil {
			return err
		}
	}

	for _, c := range changes {
		if c.Old != "" {
			continue
		}

		body := map[string]any{
			"name":                        c.Name,
			"ids":                         c.IDs,
			"use_global_settings":         true,
			"use_global_blocked_services": true,
		}
		if err := a.do(http.MethodPost, a.cfg.AdGuardURL+"/control/clients/add", true, body, nil); err != nil {
			return fmt.Errorf("add client %q: %w", c.Name, err)
		}
	}

	return nil
}

func (a *adguard) do(method, url string, auth bool, body, v any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}

		reader = bytes.NewReader(data)
	}

	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	if auth {
		req.SetBasicAuth(a.cfg.Username, a.cfg.Password)
	}

	resp, err := a.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return fmt.Errorf("%s %s: %s: %s", method, url, resp.Status, bytes.TrimSpace(message))
	}

	if v == nil {
		return nil
	}

	decoder := json.NewDecoder(io.LimitReader(resp.Body, 16<<20))
	decoder.UseNumber()

	if err := decoder.Decode(v); err != nil {
		return fmt.Errorf("decode %s: %w", url, err)
	}

	return nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	return json.Unmarshal(data, v)
}

func writeState(path string, st State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}

	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		return fmt.Errorf("write state: %w", err)
	}

	return os.Rename(path+".tmp", path)
}

// lock prevents overlapping cron runs.
func lock(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, err
	}

	return func() { _ = f.Close() }, nil
}
