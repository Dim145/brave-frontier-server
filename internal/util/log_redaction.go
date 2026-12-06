package util

// Port of utils/LogRedaction.hpp: removes secrets from the HTTP logs (deploy/log).

import "strings"

// SecretKeys is logredact::kSecretKeys:
//
//	iN7buP1i  gumi session token (every GME request)
//	LZ2PfNm4  transfer code
//	4WSu1irc  transfer password
//
// Initialize sends them empty; an empty value is left as is.
var SecretKeys = []string{"iN7buP1i", "LZ2PfNm4", "4WSu1irc"}

// RedactJSONStrings returns a copy of json where the string value of each "key": "…" pair whose
// key is in keys (SecretKeys if nil) is replaced by "<redacted>" (non-empty values only). A
// simple linear scan, like logredact::RedactJsonStrings; non-string values are left alone.
//
// Go extension (accounts, docs/accounts.md): with the default keys, the token of the Account page
// is masked too (RedactAccountPageTokens).
func RedactJSONStrings(json string, keys []string) string {
	if keys == nil {
		keys = SecretKeys
		json = RedactAccountPageTokens(json)
	}
	isSpace := func(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }

	var out strings.Builder
	out.Grow(len(json))
	pos := 0
	for pos < len(json) {
		q := strings.IndexByte(json[pos:], '"')
		if q < 0 {
			break
		}
		quote := pos + q

		// The string that starts at quote; escapes are skipped.
		end := quote + 1
		for end < len(json) && json[end] != '"' {
			if json[end] == '\\' {
				end += 2
			} else {
				end++
			}
		}
		if end >= len(json) {
			break
		}

		token := json[quote+1 : end]
		secret := false
		for _, k := range keys {
			secret = secret || token == k
		}

		next := end + 1
		if secret {
			// Expected: whitespace ':' whitespace '"' then the value.
			p := next
			for p < len(json) && isSpace(json[p]) {
				p++
			}
			if p < len(json) && json[p] == ':' {
				p++
				for p < len(json) && isSpace(json[p]) {
					p++
				}
				if p < len(json) && json[p] == '"' {
					valueEnd := p + 1
					for valueEnd < len(json) && json[valueEnd] != '"' {
						if json[valueEnd] == '\\' {
							valueEnd += 2
						} else {
							valueEnd++
						}
					}
					if valueEnd < len(json) {
						out.WriteString(json[pos:p])
						if valueEnd == p+1 {
							out.WriteString(`""`)
						} else {
							out.WriteString(`"<redacted>"`)
						}
						pos = valueEnd + 1
						continue
					}
				}
			}
		}
		out.WriteString(json[pos:next])
		pos = next
	}
	if pos < len(json) {
		out.WriteString(json[pos:])
	}
	return out.String()
}

// pageTokenMarks: what precedes the token in the URL of the Account page
// (playeraccount.PageURL) and in that of the shop (playeraccount.ShopPageURL, batch B5): both
// carry an Account page token.
var pageTokenMarks = [...]string{"/bf/web/account?t=", "/bf/web/shop?t="}

// RedactAccountPageTokens: Go extension (accounts). The token of each Account page URL
// ("…/bf/web/account?t=<token>", response of TransferCodeIssue to an empty password) is
// replaced by <redacted>: it opens the account for 15 minutes. Review 127 (2-06): likewise for
// the shop URL ("…/bf/web/shop?t=<token>", password "#shop" or "#boutique"), which carries the same token.
func RedactAccountPageTokens(s string) string {
	for _, mark := range pageTokenMarks {
		s = redactAfter(s, mark)
	}
	return s
}

// redactAfter: the token that follows each mark in s replaced by <redacted>.
func redactAfter(s, mark string) string {
	if !strings.Contains(s, mark) {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	for {
		i := strings.Index(s, mark)
		if i < 0 {
			out.WriteString(s)
			return out.String()
		}
		i += len(mark)
		out.WriteString(s[:i])
		end := i
		for end < len(s) && (s[end] >= '0' && s[end] <= '9' || s[end] >= 'a' && s[end] <= 'z' ||
			s[end] >= 'A' && s[end] <= 'Z' || s[end] == '-' || s[end] == '_') {
			end++
		}
		if end > i {
			out.WriteString("<redacted>")
		}
		s = s[end:]
	}
}
