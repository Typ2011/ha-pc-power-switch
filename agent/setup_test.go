package main

import (
	"encoding/xml"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestCheckAgent(t *testing.T) {
	_, paired := newAgent(t, "secret")
	_, pairing := newAgent(t, "")
	for _, c := range []struct {
		name, url, key string
		ok             bool
	}{
		{"paired", paired.URL, "secret", true},
		{"wrong key", paired.URL, "other", false},
		{"pairing mode", pairing.URL, "", true},
		{"key was lost", pairing.URL, "secret", false},
		{"not running", "http://127.0.0.1:1", "", false},
	} {
		if err := checkAgent(c.url, c.key); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestTaskDefinition(t *testing.T) {
	data := taskDefinition(`C:\A & B\pc-power-switch.exe`)
	var units []uint16
	for i := 2; i < len(data); i += 2 {
		units = append(units, uint16(data[i])|uint16(data[i+1])<<8)
	}
	var task struct {
		Command string `xml:"Actions>Exec>Command"`
	}
	_, body, _ := strings.Cut(string(utf16.Decode(units)), "\n") // the parser rejects the UTF-16 header line
	if err := xml.Unmarshal([]byte(body), &task); err != nil {
		t.Fatal(err)
	}
	expect(t, "command", task.Command, `"C:\A & B\pc-power-switch.exe"`)
}
