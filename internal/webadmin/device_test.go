package webadmin

import "testing"

func TestDeviceAndPlace(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15":           "Safari on Mac",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36 Edg/140.0.0.0":   "Edge on Windows",
		"Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Mobile Safari/537.36":           "Chrome on Android",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/140.0 Mobile Safari/604.1": "Chrome on iPhone",
		"Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0":                                                          "Firefox on Linux",
		"curl/8.9.1": "curl", "": "An unknown program", "Something (Windows)": "A browser on Windows",
	} {
		if got := device(ua).In("en"); got != want {
			t.Errorf("%q: %q, want %q", ua, got, want)
		}
	}
	for ip, want := range map[string]string{"127.0.0.1": "the machine of the server", "::1": "the machine of the server", "10.20.30.4": "the local network",
		"::ffff:10.0.0.2": "the local network", "fd00::1": "the local network", "203.0.113.9": "the Internet", "": "unknown place"} {
		if got := sessionPlace(ip).In("en"); got != want {
			t.Errorf("%q: %q, want %q", ip, got, want)
		}
	}
}
