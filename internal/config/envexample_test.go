package config

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// .env.example promises to list every variable the server reads (set or commented out).
func TestEnvExampleListsEveryVariable(t *testing.T) {
	b, err := os.ReadFile("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^#? ?(ADNEK_[A-Z0-9_]+)=`).FindAllStringSubmatch(string(b), -1) {
		listed[m[1]] = true
	}
	known := map[string]bool{}
	ct := reflect.TypeFor[Config]()
	for i := range ct.NumField() {
		name, _, _ := strings.Cut(ct.Field(i).Tag.Get("env"), ",")
		if name == "" {
			continue
		}
		known[name] = true
		if !listed[name] {
			t.Errorf(".env.example lacks %s", name)
		}
	}
	for name := range listed {
		if !known[name] {
			t.Errorf(".env.example lists %s, which the config does not read", name)
		}
	}
}
