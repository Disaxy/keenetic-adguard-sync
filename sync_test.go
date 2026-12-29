package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var (
	testConfig    = Config{Groups: []string{"Kids"}}
	testSchedules = map[string]string{"schedule2": "Kids"}
)

func host(mac, ip, name, schedule string) Host {
	return Host{MAC: mac, IP: ip, Name: name, Schedule: schedule, Registered: true, Active: ip != "0.0.0.0"}
}

func mustPlan(t *testing.T, cfg Config, hosts []Host, clients []Client, st State) ([]string, State, []string) {
	t.Helper()

	changes, next, warnings, err := plan(cfg, hosts, testSchedules, clients, st)
	if err != nil {
		t.Fatal(err)
	}

	out := make([]string, 0, len(changes))
	for _, c := range changes {
		out = append(out, c.Old+">"+c.Name+"="+strings.Join(c.IDs, ","))
	}

	return out, next, warnings
}

func assertEqual(t *testing.T, got []string, want ...string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestGroupDevicesShareOneClientAndOtherDevicesGetTheirOwn(t *testing.T) {
	hosts := []Host{
		host("02:00:00:00:00:01", "192.168.1.1", "Tablet", "schedule2"),
		host("02:00:00:00:00:02", "192.168.1.2", "Console", "schedule2"),
		host("02:00:00:00:00:03", "192.168.1.3", "Laptop ", ""),
		host("02:00:00:00:00:04", "0.0.0.0", "Offline", ""),
		host("02:00:00:00:00:05", "192.168.1.5", "02:00:00:00:00:05", ""),
	}

	got, _, _ := mustPlan(t, testConfig, hosts, []Client{{"Kids", []string{"192.168.1.99"}}}, State{})

	assertEqual(t, got, "Kids>Kids=192.168.1.1,192.168.1.2,192.168.1.99", ">Laptop=192.168.1.3")
}

func TestManualClientKeepsItsIP(t *testing.T) {
	hosts := []Host{host("02:00:00:00:00:01", "192.168.1.1", "Phone", "")}

	got, _, warnings := mustPlan(t, testConfig, hosts, []Client{{"mine", []string{"192.168.1.1"}}}, State{})

	assertEqual(t, got)

	if len(warnings) != 1 || !strings.Contains(warnings[0], `"mine"`) {
		t.Fatalf("warnings: %q", warnings)
	}
}

func TestOfflineDeviceKeepsLastIPAndSecondRunIsQuiet(t *testing.T) {
	hosts := []Host{host("02:00:00:00:00:01", "192.168.1.1", "Phone", "")}
	_, st, _ := mustPlan(t, testConfig, hosts, nil, State{})

	hosts[0] = host("02:00:00:00:00:01", "0.0.0.0", "Phone", "")
	got, _, _ := mustPlan(t, testConfig, hosts, []Client{{"Phone", []string{"192.168.1.1"}}}, st)

	assertEqual(t, got)
}

func TestChangedIPAndRenameUpdateTheOwnClient(t *testing.T) {
	st := State{Devices: map[string]string{"02:00:00:00:00:01": "Phone"}, Managed: map[string][]string{"Phone": {"192.168.1.1"}}}
	hosts := []Host{host("02:00:00:00:00:01", "192.168.1.2", "New phone", "")}

	got, next, _ := mustPlan(t, testConfig, hosts, []Client{{"Phone", []string{"192.168.1.1", "manual-id"}}}, st)

	assertEqual(t, got, "Phone>New phone=192.168.1.2,manual-id")

	if _, ok := next.Managed["Phone"]; ok || next.Devices["02:00:00:00:00:01"] != "New phone" {
		t.Fatalf("state: %+v", next)
	}
}

func TestDeviceMovedIntoGroupReleasesIPWithoutDeletingItsClient(t *testing.T) {
	st := State{Devices: map[string]string{"02:00:00:00:00:01": "Phone"}, Managed: map[string][]string{"Phone": {"192.168.1.1"}}}
	hosts := []Host{host("02:00:00:00:00:01", "192.168.1.1", "Phone", "schedule2")}

	got, _, _ := mustPlan(t, testConfig, hosts, []Client{{"Kids", []string{"192.168.1.99"}}, {"Phone", []string{"192.168.1.1"}}}, st)

	assertEqual(t, got, "Kids>Kids=192.168.1.1,192.168.1.99", "Phone>Phone=02:00:00:00:00:01")
}

func TestExcludedSegmentStillJoinsItsGroup(t *testing.T) {
	cfg := Config{Groups: []string{"Kids"}, ExcludeSegments: []string{"Guest"}}
	hosts := []Host{host("02:00:00:00:00:01", "192.168.1.1", "Visitor", ""), host("02:00:00:00:00:02", "192.168.1.2", "Tablet", "schedule2")}
	hosts[0].Interface.Name, hosts[1].Interface.Name = "Guest", "Guest"

	got, _, _ := mustPlan(t, cfg, hosts, nil, State{})

	assertEqual(t, got, ">Kids=192.168.1.2")
}

func TestMissingGroupScheduleStopsTheRun(t *testing.T) {
	_, _, _, err := plan(Config{Groups: []string{"Teens"}}, nil, testSchedules, nil, State{})
	if err == nil {
		t.Fatal("want error")
	}
}

func TestRunSendsSettingsBackUntouchedAndDryRunWritesNothing(t *testing.T) {
	var posted []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/show/ip/hotspot":
			_, _ = io.WriteString(w, `{"host":[{"mac":"02:00:00:00:00:01","ip":"192.168.1.1","name":"Tablet","registered":true,"schedule":"schedule2"}]}`)
		case "/schedule":
			_, _ = io.WriteString(w, `{"schedule2":{"description":"Kids"}}`)
		case "/control/clients":
			_, _ = io.WriteString(w, `{"clients":[{"name":"Kids","ids":["192.168.1.99"],"upstreams":["u"],"upstreams_cache_size":4294967295}]}`)
		default:
			body, _ := io.ReadAll(r.Body)
			posted = append(posted, r.URL.Path+" "+string(body))
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	cfg := Config{AdGuardURL: server.URL, RCIURL: server.URL, StateFile: filepath.Join(dir, "state.json"), Groups: []string{"Kids"}}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}

	configPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(configPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := run([]string{"-config", configPath, "--dry-run"}, io.Discard); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(cfg.StateFile); err == nil || len(posted) != 0 {
		t.Fatalf("dry run wrote something: %q", posted)
	}

	if err := run([]string{"-config", configPath}, io.Discard); err != nil {
		t.Fatal(err)
	}

	assertEqual(t, posted, `/control/clients/update {"data":{"ids":["192.168.1.1","192.168.1.99"],"name":"Kids","upstreams":["u"],"upstreams_cache_size":4294967295},"name":"Kids"}`)
}

func TestApplyMovesEveryIDBetweenClientsWithoutClashes(t *testing.T) {
	held := map[string][]string{"Kids": {"192.168.1.99"}, "Phone": {"192.168.1.1"}}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string
			Data struct{ IDs []string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}

		for name, ids := range held {
			if name != body.Name && slices.ContainsFunc(body.Data.IDs, func(id string) bool { return slices.Contains(ids, id) }) {
				http.Error(w, "clash", http.StatusBadRequest)
				return
			}
		}

		held[body.Name] = body.Data.IDs
	}))
	defer server.Close()

	api := &adguard{http: server.Client(), cfg: Config{AdGuardURL: server.URL}}
	changes := []Change{
		{Old: "Kids", OldIDs: []string{"192.168.1.99"}, Client: Client{"Kids", []string{"192.168.1.1", "192.168.1.99"}}},
		{Old: "Phone", OldIDs: []string{"192.168.1.1"}, Client: Client{"Phone", []string{"02:00:00:00:00:01"}}},
	}

	if err := api.apply(changes, map[string]map[string]any{"Kids": {}, "Phone": {}}); err != nil {
		t.Fatal(err)
	}

	assertEqual(t, held["Kids"], "192.168.1.1", "192.168.1.99")
	assertEqual(t, held["Phone"], "02:00:00:00:00:01")
}
