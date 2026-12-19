package limits

import (
	"os"
	"strings"
	"testing"
)

func TestEntryEnvironment(t *testing.T) {
	t.Setenv(Entry.Env, "")
	if err := os.Unsetenv(Entry.Env); err != nil {
		t.Fatal(err)
	}
	if got := Entry.Value(); got != 134217728 {
		t.Fatalf("default entry limit = %d", got)
	}
	if err := Validate(); err != nil {
		t.Fatal(err)
	}

	t.Setenv(Entry.Env, "268435456")
	if got := Entry.Value(); got != 268435456 {
		t.Fatalf("configured entry limit = %d", got)
	}
	if err := Validate(); err != nil {
		t.Fatal(err)
	}

	for _, invalid := range []string{"", "0", "-1", "536870913", "invalid"} {
		t.Setenv(Entry.Env, invalid)
		if err := Validate(); err == nil || !strings.Contains(err.Error(), Entry.Env) {
			t.Errorf("Validate(%q) = %v", invalid, err)
		}
	}
}
