package coderepo

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func configuredEntry() Entry {
	return Entry{Repository: Repository{ID: "a1b2c3d4", Repository: "Acme/sdk", Include: []string{"src/**"}, DefaultRole: "Client SDK"}}
}

func TestRegistryRoundTripAndPrivateMode(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".repos")
	e := configuredEntry()
	e.Token = "sample-private-value"
	if entries, err := Load(root); err != nil || len(entries) != 0 {
		t.Fatalf("missing registry: %v %v", entries, err)
	}
	if err := Save(root, []Entry{e}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(root)
	if err != nil || !reflect.DeepEqual(got, []Entry{e}) {
		t.Fatalf("round trip mismatch: %v", err)
	}
	b, _ := json.Marshal(got[0].Repository)
	if strings.Contains(string(b), e.Token) {
		t.Fatal("public definition contains credential")
	}
	duplicate := e
	duplicate.ID = "eeeebbbb"
	duplicate.Repository.Repository = "acme/SDK"
	if err := Save(root, []Entry{e, duplicate}); err == nil {
		t.Fatal("duplicate GitHub repository accepted")
	}
	got, err = Load(root)
	if err != nil || len(got) != 1 {
		t.Fatal("invalid edit replaced registry")
	}
	name := filepath.Join(root, "registry.json")
	if err := os.Chmod(name, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil {
		t.Fatal("read a non-private registry")
	}
}

func TestRegistryRefusesSymlink(t *testing.T) {
	root := t.TempDir()
	destination := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(destination, []byte(`{"repositories":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(destination, filepath.Join(root, "registry.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil {
		t.Fatal("followed registry symlink")
	}
}

func TestSelectionAndCredentialValidation(t *testing.T) {
	e := configuredEntry()
	e.TokenEnv = "TRIAGELAB_TEST_CODE_REPO"
	t.Setenv(e.TokenEnv, "")
	if _, err := e.Credential(); err == nil {
		t.Fatal("missing environment credential silently became anonymous")
	}
	t.Setenv(e.TokenEnv, "valid-fixture-secret")
	if got, err := e.Credential(); got != "valid-fixture-secret" || err != nil {
		t.Fatal("configured credential unavailable")
	}
	for name, selections := range map[string][]Selection{
		"unknown":        {{ID: "11223344"}},
		"duplicate":      {{ID: e.ID}, {ID: e.ID}},
		"traversal":      {{ID: e.ID, Ref: "../other"}},
		"header control": {{ID: e.ID, Ref: "ref\r\ntoken"}},
		"oversize role":  {{ID: e.ID, Role: strings.Repeat("a", 1025)}},
	} {
		if err := ValidateSelections([]Entry{e}, selections); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	for _, name := range []string{"../owner/repo", "https://example.com/repo", "owner/..", "owner/repo?select"} {
		invalid := e
		invalid.Repository.Repository = name
		if err := ValidateEntries([]Entry{invalid}); err == nil {
			t.Errorf("accepted repository %q", name)
		}
	}
}
