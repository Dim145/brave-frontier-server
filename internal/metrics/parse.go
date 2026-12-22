package metrics

import (
	"strconv"
	"strings"
)

// Series is a series of the Prometheus text format.
type Series struct {
	Name   string
	Labels map[string]string
	Value  float64
}

// Parse reads the Prometheus text format (0.0.4) as Registry.Write writes it: one
// series per line, "name{label="value",…} number"; comments are skipped.
func Parse(text []byte) []Series {
	var out []Series
	for _, line := range strings.Split(string(text), "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		s := Series{Labels: map[string]string{}}
		rest := line
		if i := strings.IndexByte(line, '{'); i >= 0 {
			s.Name = line[:i]
			rest = line[i+1:]
			for {
				eq := strings.IndexByte(rest, '=')
				if eq < 0 || len(rest) < eq+2 || rest[eq+1] != '"' {
					break
				}
				key := rest[:eq]
				var val strings.Builder
				j := eq + 2
				for ; j < len(rest) && rest[j] != '"'; j++ {
					if rest[j] == '\\' && j+1 < len(rest) {
						j++
						switch rest[j] {
						case 'n':
							val.WriteByte('\n')
						default:
							val.WriteByte(rest[j])
						}
						continue
					}
					val.WriteByte(rest[j])
				}
				s.Labels[key] = val.String()
				rest = rest[min(j+1, len(rest)):]
				if strings.HasPrefix(rest, ",") {
					rest = rest[1:]
					continue
				}
				break
			}
			rest = strings.TrimPrefix(rest, "}")
		} else if i := strings.IndexByte(line, ' '); i >= 0 {
			s.Name, rest = line[:i], line[i:]
		} else {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(rest), 64)
		if err != nil {
			continue
		}
		s.Value = v
		out = append(out, s)
	}
	return out
}
