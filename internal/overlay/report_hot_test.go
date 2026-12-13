package overlay

import "testing"

// TestReportHot: a preview says "without a restart" only when every file it writes is
// reloaded live; a file read at startup, or nothing to write, says otherwise.
func TestReportHot(t *testing.T) {
	hot := FileReport{Spec: Spec{Path: PathArenaBots, Kind: Kind{Apply: ApplyHot}}, Changed: true}
	boot := FileReport{Spec: Spec{Path: PathHunterEvent, Kind: Kind{Apply: ApplyBoot}}, Changed: true}
	same := FileReport{Spec: Spec{Path: PathRaids, Kind: Kind{Apply: ApplyBoot}}, Changed: true, NoChange: true}
	for name, c := range map[string]struct {
		files []FileReport
		want  bool
	}{
		"hot only":                    {[]FileReport{hot}, true},
		"hot, an identical boot file": {[]FileReport{hot, same}, true},
		"hot and boot":                {[]FileReport{hot, boot}, false},
		"boot only":                   {[]FileReport{boot}, false},
		"nothing written":             {[]FileReport{same}, false},
		"no file":                     {nil, false},
	} {
		r := Report{Files: c.files}
		if got := r.Hot(); got != c.want {
			t.Errorf("%s: Hot() = %v, want %v", name, got, c.want)
		}
	}
}
