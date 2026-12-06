package stack

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStackLifecycle(t *testing.T) {
	r := resourceRecord{Kind: "container", Name: "shop-web", ID: "old", Operation: "op", Input: "digest"}
	labels := resourceLabels("owner", r)
	if err := r.verify("owner", "old", labels); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{ownerLabel, operationLabel, inputLabel} {
		copy := resourceLabels("owner", r)
		copy[key] = "foreign"
		if err := r.verify("owner", "old", copy); err == nil {
			t.Fatalf("accepted wrong %s", key)
		}
	}
	if err := r.verify("owner", "new", labels); err == nil {
		t.Fatal("adopted replacement")
	}
	r.ID = ""
	if err := r.verify("owner", "new", labels); err != nil {
		t.Fatal("could not recover resource created before journal commit")
	}
}

func TestRuntimeFingerprint(t *testing.T) {
	r := runtimeState{dir: t.TempDir(), Networks: map[string]string{"default": "network-1"}}
	ca := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(ca, []byte("ca-v1"), 0600); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nprintf '%s' image-id\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	hash := func() string {
		t.Helper()
		h, e := r.serviceInput(t.Context(), map[string]any{"image": "example", "volumes": []string{ca + ":/certs/root.crt:ro"}})
		if e != nil {
			t.Fatal(e)
		}
		return h
	}
	initial := hash()
	r.Networks["default"] = "network-2"
	moved := hash()
	if moved == initial {
		t.Fatal("network change reused old container")
	}
	if err := os.WriteFile(ca, []byte("ca-v2"), 0600); err != nil {
		t.Fatal(err)
	}
	if hash() == moved {
		t.Fatal("CA change reused old process")
	}
}
