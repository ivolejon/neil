package main

import "testing"

func TestParseDashboardArgs(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		dir      string
		showCode bool
		help     bool
		ok       bool
	}{
		{"plain defaults on", []string{"/run/dir"}, "/run/dir", true, false, true},
		{"flag before dir", []string{"--show-code", "/run/dir"}, "/run/dir", true, false, true},
		{"flag after dir", []string{"/run/dir", "--show-code"}, "/run/dir", true, false, true},
		{"no-code before dir", []string{"--no-show-code", "/run/dir"}, "/run/dir", false, false, true},
		{"no-code after dir", []string{"/run/dir", "--no-show-code"}, "/run/dir", false, false, true},
		{"help", []string{"--help"}, "", false, true, true},
		{"short help", []string{"-h"}, "", false, true, true},
		{"missing dir", nil, "", false, false, false},
		{"flag only", []string{"--show-code"}, "", false, false, false},
		{"duplicate flag", []string{"--show-code", "--show-code", "/run/dir"}, "", false, false, false},
		{"duplicate no-code", []string{"--no-show-code", "--no-show-code", "/run/dir"}, "", false, false, false},
		{"conflicting flags", []string{"--show-code", "--no-show-code", "/run/dir"}, "", false, false, false},
		{"two dirs", []string{"/a", "/b"}, "", false, false, false},
		{"unknown flag", []string{"--bogus", "/run/dir"}, "", false, false, false},
		{"help with extra", []string{"--help", "/run/dir"}, "", false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, showCode, help, ok := parseDashboardArgs(tc.args)
			if dir != tc.dir || showCode != tc.showCode || help != tc.help || ok != tc.ok {
				t.Errorf("parseDashboardArgs(%v) = (%q, %v, %v, %v), want (%q, %v, %v, %v)",
					tc.args, dir, showCode, help, ok, tc.dir, tc.showCode, tc.help, tc.ok)
			}
		})
	}
}
