package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/capsailer/capsailer-cli/pkg/verify"
)

func TestResolvePassword(t *testing.T) {
	env := func(value string) func(string) string {
		return func(key string) string {
			if key == passwordEnvVar {
				return value
			}
			return ""
		}
	}

	tests := []struct {
		name      string
		flag      string
		stdinFlag bool
		stdin     string
		env       string
		want      string
		wantFlag  bool
		wantErr   string
	}{
		{name: "nothing set", want: ""},
		{name: "flag", flag: "secret", want: "secret", wantFlag: true},
		{name: "env", env: "from-env", want: "from-env"},
		{name: "flag wins over env", flag: "secret", env: "from-env", want: "secret", wantFlag: true},
		{name: "stdin", stdinFlag: true, stdin: "piped\n", want: "piped"},
		{name: "stdin keeps inner spaces", stdinFlag: true, stdin: "a b\r\n", want: "a b"},
		{name: "stdin wins over env", stdinFlag: true, stdin: "piped", env: "from-env", want: "piped"},
		{name: "stdin empty", stdinFlag: true, stdin: "\n", wantErr: "no password"},
		{name: "stdin and flag", stdinFlag: true, stdin: "x", flag: "y", wantErr: "cannot be used together"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, fromFlag, err := resolvePassword(tt.flag, tt.stdinFlag, strings.NewReader(tt.stdin), env(tt.env))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want || fromFlag != tt.wantFlag {
				t.Errorf("got (%q, %v), want (%q, %v)", got, fromFlag, tt.want, tt.wantFlag)
			}
		})
	}
}

func TestLegacyTargetRef(t *testing.T) {
	tests := map[string]string{
		"nutanix_nai-api_v2.8.1.tar": "reg:5000/nutanix/nai-api:v2.8.1",
		"nginx_1.25.tar":             "reg:5000/nginx:1.25",
	}
	for file, want := range tests {
		if got := legacyTargetRef("/tmp/images/"+file, "reg:5000"); got != want {
			t.Errorf("legacyTargetRef(%s) = %s, want %s", file, got, want)
		}
	}
}

func TestRootCommandSilencesUsage(t *testing.T) {
	if !rootCmd.SilenceUsage {
		t.Error("runtime errors should not print the usage text")
	}
}

func TestVersion(t *testing.T) {
	old := Version
	defer func() { Version = old }()

	Version = "1.2.3"
	if got := version(); got != "1.2.3" {
		t.Errorf("version() = %q, want 1.2.3", got)
	}
	if rootCmd.Version == "" {
		t.Error("root command has no version")
	}
}

func TestPrintReport(t *testing.T) {
	ok := verify.Check{Ref: "r:5000/nginx:1.25", Found: true, InBundle: true, Sources: []string{"archive: nginx.tar"}}
	gone := verify.Check{Ref: "r:5000/busybox:1.36", Sources: []string{"chart: web-1.0.0"}}
	broken := verify.Check{Ref: "r:5000/redis:7", InBundle: true, Err: errors.New("denied")}

	t.Run("all present", func(t *testing.T) {
		var out strings.Builder
		if err := printReport(&out, &verify.Report{Checks: []verify.Check{ok}}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(out.String(), "All 1 image(s) are in the registry.") {
			t.Errorf("output = %q", out.String())
		}
	})

	t.Run("missing and failed images fail the command and are listed", func(t *testing.T) {
		var out strings.Builder
		err := printReport(&out, &verify.Report{
			Checks:   []verify.Check{gone, ok, broken},
			Warnings: []string{"chart web: something"},
		})
		if err == nil || !strings.Contains(err.Error(), "1 missing, 1 could not be checked") {
			t.Fatalf("err = %v", err)
		}
		for _, want := range []string{
			"Warning: chart web: something",
			"MISSING  r:5000/busybox:1.36  (chart: web-1.0.0; not in the bundle)",
			"ERROR    r:5000/redis:7: denied",
			"ok       r:5000/nginx:1.25",
			"2 of 3 image(s) are not confirmed",
		} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("output lacks %q:\n%s", want, out.String())
			}
		}
	})
}
