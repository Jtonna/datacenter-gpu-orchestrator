package config

import (
	"reflect"
	"strings"
	"testing"
)

// CR-10: the logging settings are ordinary live settings with these defaults.
func TestLogsSettingsDefaultsAndSchema(t *testing.T) {
	c, err := Build(NewDocument(), Bootstrap{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Logs, Logs{Enabled: true, ClientIntake: true}) {
		t.Fatalf("defaults = %+v", c.Logs)
	}
	if y := mustParse(t, "profiles: {}\n"); !reflect.DeepEqual(y.Logs, DefaultLogs()) {
		t.Fatalf("a YAML configuration has %+v", y.Logs)
	}
	want := map[string]any{"logs_enabled": true, "logs_store_url": "", "logs_push_url": "", "logs_client_intake": true}
	for k, def := range want {
		f, ok := SettingFieldByKey(ScopeSettings, k)
		if !ok || f.Section != "logs" || f.Default != def || f.RestartRequired || f.Description == "" {
			t.Errorf("%s field = %+v", k, f)
		}
	}
}

func TestLogsSettingsApplyAndValidate(t *testing.T) {
	d := NewDocument()
	d.Settings = map[string]any{"logs_enabled": false, "logs_store_url": " http://logs.example:9428/logs ",
		"logs_push_url": " https://logs.example:8443/push ", "logs_client_intake": false}
	c, err := Build(d, Bootstrap{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Logs, Logs{Enabled: false, StoreURL: "http://logs.example:9428/logs", PushURL: "https://logs.example:8443/push"}) {
		t.Fatalf("%+v", c.Logs)
	}
	for key, bad := range map[string]any{"logs_store_url": "logs.example:9428", "logs_push_url": "logs.example:9428",
		"logs_enabled": "yes", "logs_client_intake": 1.0} {
		d := NewDocument()
		d.Settings[key] = bad
		if _, err := Build(d, Bootstrap{}, Options{}); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s = %v: want an error that names the key, got %v", key, bad, err)
		}
	}
	for _, bad := range []string{"ftp://logs.example/", "http://user:pw@logs.example/", "http:///x", "http://logs.example/#frag"} {
		d := NewDocument()
		d.Settings["logs_push_url"] = bad
		if _, err := Build(d, Bootstrap{}, Options{}); err == nil {
			t.Errorf("logs_push_url %q accepted", bad)
		}
	}
	for _, bad := range []string{"ftp://logs.example/", "http://user:pw@logs.example/", "http:///x", "http://logs.example/logs?x=1", "http://logs.example/#frag"} {
		d := NewDocument()
		d.Settings["logs_store_url"] = bad
		if _, err := Build(d, Bootstrap{}, Options{}); err == nil {
			t.Errorf("logs_store_url %q accepted", bad)
		}
	}
}

// The log store's retention and disk cap were settings to v115; the store is
// a separate service now. A stored document that still has them opens, and
// a YAML file that has them is read.
func TestLogsRetiredSettings(t *testing.T) {
	d, unknown, err := ParseStoredDocument([]byte(`{"settings":{"logs_retention_days":14,"logs_max_disk_gib":20,"logs_enabled":true}}`))
	if err != nil || len(unknown) != 0 || len(d.Settings) != 1 {
		t.Fatalf("%v %v %v", d, unknown, err)
	}
	if _, err := Build(d, Bootstrap{}, Options{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := SettingFieldByKey(ScopeSettings, "logs_retention_days"); ok {
		t.Fatal("logs_retention_days is still a setting")
	}
	if y := mustParse(t, "profiles: {}\nlogs: {retention_days: 30, max_disk_gib: 50}\n"); !reflect.DeepEqual(y.Logs, DefaultLogs()) {
		t.Fatalf("%+v", y.Logs)
	}
}
