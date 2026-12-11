package main

import (
	"net/netip"
	"testing"
)

func TestAllowedFileURL(t *testing.T) {
	for _, v := range []string{"https://files.oaiusercontent.com/file-a?sig=x", "https://files.oaiusercontent.com:443/file-a"} {
		if !allowedFileURL(v) {
			t.Errorf("rejected allowed URL")
		}
	}
	for _, v := range []string{"http://files.oaiusercontent.com/a", "https://files.oaiusercontent.com.evil.test/a", "https://files.oaiusercontent.com@localhost/a", "https://localhost/a", "https://files.oaiusercontent.com:8443/a", "https://files.oaiusercontent.com/a#frag", "https://user@files.oaiusercontent.com/a"} {
		if allowedFileURL(v) {
			t.Errorf("accepted disallowed URL: %s", v)
		}
	}
}
func TestPublicIP(t *testing.T) {
	for _, v := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "::1", "fc00::1", "::ffff:127.0.0.1"} {
		if publicIP(netip.MustParseAddr(v)) {
			t.Errorf("accepted private address %s", v)
		}
	}
	if !publicIP(netip.MustParseAddr("8.8.8.8")) {
		t.Error("rejected public address")
	}
}

func TestAzureFileOrigin(t *testing.T) {
	if !allowedFileURL("https://oaisdmntprdenmarkeast.blob.core.windows.net/container/file?sig=test") {
		t.Fatal("rejected observed ChatGPT storage origin")
	}
	for _, v := range []string{"https://other.blob.core.windows.net/a", "https://oaisdmntprdenmarkeast.blob.core.windows.net.evil.test/a", "http://oaisdmntprdenmarkeast.blob.core.windows.net/a", "https://oaisdmntprdenmarkeast.blob.core.windows.net:8443/a"} {
		if allowedFileURL(v) {
			t.Errorf("accepted disallowed origin: %s", v)
		}
	}
}

func TestCodexFileOrigin(t *testing.T) {
	if !allowedFileURL("https://sdmntprdenmarkeast.oaiusercontent.com/file?sig=test") {
		t.Fatal("rejected observed Codex file origin")
	}
	for _, rawURL := range []string{
		"https://other.oaiusercontent.com/file",
		"https://sdmntprdenmarkeast.oaiusercontent.com.example.org/file",
		"http://sdmntprdenmarkeast.oaiusercontent.com/file",
		"https://sdmntprdenmarkeast.oaiusercontent.com:8443/file",
	} {
		if allowedFileURL(rawURL) {
			t.Errorf("accepted disallowed origin: %s", rawURL)
		}
	}
}
