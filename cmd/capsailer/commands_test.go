package main

import (
	"strings"
	"testing"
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
