package webadmin

// The device and the place of a session, in words: what an operator recognises, where the browser
// sends a line of versions and the network an address.

import (
	"net/netip"
	"strings"

	"bfserver/internal/i18n"
)

// device names the browser and the system of a User-Agent ("Firefox on Windows"). It is what the
// browser says of itself: a clue, not a proof.
func device(ua string) i18n.Msg {
	first := func(pairs ...string) string {
		for i := 0; i < len(pairs); i += 2 {
			if strings.Contains(ua, pairs[i]) {
				return pairs[i+1]
			}
		}
		return ""
	}
	browser := first("Claude/", "Claude", "Edg/", "Edge", "EdgA/", "Edge", "OPR/", "Opera", "SamsungBrowser/", "Samsung Internet", "Firefox/", "Firefox", "FxiOS/", "Firefox",
		"CriOS/", "Chrome", "HeadlessChrome/", "Chrome", "Chrome/", "Chrome", "Safari/", "Safari", "curl/", "curl")
	system := first("iPhone", "iPhone", "iPad", "iPad", "Android", "Android", "Windows", "Windows", "Macintosh", "Mac", "CrOS", "ChromeOS", "Linux", "Linux")
	switch {
	case browser != "" && system != "":
		return tr.M("%s on %s##device", browser, system)
	case browser != "":
		return i18n.Msg{ID: browser}
	case system != "":
		return tr.M("A browser on %s", system)
	}
	return tr.N("An unknown program")
}

// sessionPlace says where an address is: this machine, the local network, the Internet.
func sessionPlace(ip string) i18n.Msg {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return tr.N("unknown place")
	}
	switch a = a.Unmap(); {
	case a.IsLoopback():
		return tr.N("the machine of the server")
	case a.IsPrivate() || a.IsLinkLocalUnicast():
		return tr.N("the local network")
	}
	return tr.N("the Internet")
}
