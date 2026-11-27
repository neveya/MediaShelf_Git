package main

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"testing"
)

func TestStartupSettingsAuthorizationAndPersistence(t *testing.T) {
	s := testServer(t)
	oldRead, oldWrite := readStartupEntry, writeStartupEntry
	defer func() { readStartupEntry, writeStartupEntry = oldRead, oldWrite }()
	entries := map[string]string{}
	writes := 0
	readStartupEntry = func(name string) (string, error) { return entries[name], nil }
	writeStartupEntry = func(name, command string, enabled bool) error {
		writes++
		if enabled {
			entries[name] = command
		} else {
			delete(entries, name)
		}
		return nil
	}
	if w := request(s, false, "POST", "/api/startup-settings", `{"enabled":true}`); w.Code != 403 || writes != 0 {
		t.Fatal("public startup modification")
	}
	if w := request(s, true, "GET", "/api/startup-settings", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatal("default not off")
	}
	if w := request(s, true, "POST", "/api/startup-settings", `{}`); w.Code != 400 || writes != 0 {
		t.Fatal("missing enabled")
	}
	if w := request(s, true, "POST", "/api/startup-settings", `{"enabled":true}`); w.Code != 200 || len(entries) != 1 {
		t.Fatal(w.Body.String())
	}
	for _, command := range entries {
		if !strings.Contains(command, " --data ") || !strings.HasSuffix(command, " --no-browser") {
			t.Fatal(command)
		}
	}
	if w := request(s, true, "GET", "/api/startup-settings", ""); !strings.Contains(w.Body.String(), `"needsUpdate":false`) {
		t.Fatal(w.Body.String())
	}
	for k := range entries {
		entries[k] = "old.exe"
	}
	if w := request(s, true, "GET", "/api/startup-settings", ""); !strings.Contains(w.Body.String(), `"needsUpdate":true`) {
		t.Fatal("old path undetected")
	}
	writeStartupEntry = func(string, string, bool) error { return errors.New("denied") }
	if w := request(s, true, "POST", "/api/startup-settings", `{"enabled":false}`); w.Code != 500 || len(entries) != 1 {
		t.Fatal("failure not reported")
	}
	writeStartupEntry = func(name, command string, enabled bool) error { delete(entries, name); return nil }
	if w := request(s, true, "POST", "/api/startup-settings", `{"enabled":false}`); w.Code != 200 || len(entries) != 0 {
		t.Fatal("disable")
	}
}
func TestStartupCommandAndPortDiagnostic(t *testing.T) {
	a, command := startupIdentity(`C:\My App\MediaShelf.exe`, `C:\My Data\MediaShelf-data`)
	b, _ := startupIdentity(`C:\Other\new.exe`, `c:\my data\mediashelf-data`)
	c, _ := startupIdentity(`C:\Other\new.exe`, `C:\Other Data`)
	if a != b || a == c {
		t.Fatal("unstable registration identity")
	}
	if command != `"C:\My App\MediaShelf.exe" --data "C:\My Data\MediaShelf-data" --no-browser` {
		t.Fatal(command)
	}
	message := listenFailure("감상", 8787, fmt.Errorf("listen: %w", syscall.Errno(10048)))
	if !strings.Contains(message, "8787") || !strings.Contains(message, "트레이") {
		t.Fatal(message)
	}
	if strings.Contains(listenFailure("관리", 8788, errors.New("other")), "이미 다른") {
		t.Fatal("misdiagnosed error")
	}
}
