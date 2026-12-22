package diag

// The first steps of a new install: what a server needs before players arrive, and still needs
// afterwards (docs/web/diagnostics.md § "First steps").

import (
	"context"
	"strings"
	"time"

	"bfserver/internal/adminauth"
)

// Address is how the players and the visitors reach the server, from its settings.
type Address struct {
	Host    string // BF_PUBLIC_HOST; "": the host each phone asked for
	Web     string // BF_WEB_BASE_URL; "": not set
	WebSite bool   // the public site is served (BF_WEB_PUBLIC)
}

// SetupStep is one of the first steps.
type SetupStep struct {
	// Code: setup.password, setup.owner, setup.initial_account, setup.two_factor, setup.tables,
	// setup.files, setup.backups, setup.address, setup.push.
	Code string `json:"code"`
	Done bool   `json:"done"`
	Text string `json:"text"` // what was found
	Why  string `json:"why"`  // why it matters
	// Facts: Count and Total (accounts, files), Reason (what is missing of setup.address: host,
	// web, both; the code of the verdict for setup.backups).
	Facts  Facts   `json:"facts"`
	Action *Action `json:"action"`
}

// Setup is the state of the first steps.
type Setup struct {
	At        Time        `json:"at"`
	Steps     []SetupStep `json:"steps"`
	Done      int         `json:"done"`
	Ready     bool        `json:"ready"` // every step is done, and every check could run
	Unchecked []Unchecked `json:"unchecked,omitempty"`
}

// SetupOptions narrows the check.
type SetupOptions struct {
	// WithoutAccounts leaves the administrator accounts unread (MCP server).
	WithoutAccounts bool
}

// setupSample is the number of unit pictures looked for: enough to tell a missing folder from a
// few missing files.
const setupSample = 300

// Setup checks the first steps at instant at.
func (s *Service) Setup(ctx context.Context, at time.Time, o SetupOptions) Setup {
	out := Setup{At: Time(at.Unix()), Steps: []SetupStep{}}
	add := func(st SetupStep) {
		out.Steps = append(out.Steps, st)
		if st.Done {
			out.Done++
		}
	}
	skip := func(check, why string) { out.Unchecked = append(out.Unchecked, Unchecked{check, why}) }

	if o.WithoutAccounts {
		skip("accounts", "the administrator accounts are read in the admin only")
	} else if accs, err := adminauth.Accounts(ctx, s.cfg.DB); err != nil {
		s.cfg.Log.Warn("diagnostics: check failed", "check", "setup accounts", "error", err)
		skip("accounts", "the check failed (details in the server log)")
	} else {
		for _, st := range setupAccounts(accs) {
			add(st)
		}
	}

	tables := SetupStep{Code: "setup.tables", Why: "The tables hold the units, the quests and the texts: without them the game opens on nothing.",
		Action: &Action{"open_settings", "See the setting", "/system#BF_MST_ROOT"}}
	snap := s.cfg.Catalog()
	if snap != nil {
		n := snap.Counts()
		tables.Facts.Count, tables.Facts.Total = int64(n.Units), int64(n.Missions)
		tables.Done = n.Units > 0 && n.Missions > 0
	}
	tables.Text = "The tables of the game were not found where BF_MST_ROOT points."
	if tables.Done {
		tables.Text = "The tables of the game are read: " + count(tables.Facts.Count, "unit") + ", " + count(tables.Facts.Total, "mission") + "."
	}
	add(tables)
	if s.cfg.HasFile == nil || !tables.Done {
		skip("files", "the pictures cannot be looked for without the tables")
	} else {
		units := snap.Units()
		step := max(len(units)/setupSample, 1)
		f := SetupStep{Code: "setup.files", Why: "The phones download the pictures and the sounds from this server: a missing file shows as a blank.",
			Action: &Action{"open_missing_files", "See the missing files", "/operations/missing-files"}}
		for i := 0; i < len(units); i += step {
			f.Facts.Total++
			if !s.cfg.HasFile(units[i].Thumb()) {
				f.Facts.Count++
			}
		}
		f.Done = f.Facts.Count*20 <= f.Facts.Total // a few units never had a picture
		if f.Facts.Count == 0 {
			f.Text = "The files of the game are there: " + count(f.Facts.Total, "picture") + " looked for, all found."
		} else {
			f.Text = count(f.Facts.Total, "unit picture") + " looked for, " + itoa(f.Facts.Count) + " missing."
		}
		add(f)
	}

	if b := s.BackupState(at); b.Verdict.Code == "backup.unknown" {
		skip("backups", b.Verdict.Text)
	} else {
		st := SetupStep{Code: "setup.backups", Done: b.Healthy, Text: b.Verdict.Text, Facts: Facts{Reason: b.Verdict.Code},
			Why: "Without a backup, a broken disk or a wrong command loses every player's progress.", Action: b.Verdict.Action}
		if st.Action == nil {
			st.Action = &Action{"open_backups", "See the backups", "/backups"}
		}
		add(st)
	}

	if s.cfg.Address != nil {
		a := s.cfg.Address()
		st := SetupStep{Code: "setup.address", Why: "The game tells each phone where to download its files and open its pages: a wrong address leaves it loading for ever.",
			Action: &Action{"open_settings", "See the setting", "/system#BF_PUBLIC_HOST"}}
		var missing []string
		if a.Host == "" {
			missing, st.Facts.Reason = append(missing, "BF_PUBLIC_HOST"), "host"
		}
		if a.WebSite && a.Web == "" {
			missing = append(missing, "BF_WEB_BASE_URL")
			if st.Facts.Reason = "web"; a.Host == "" {
				st.Facts.Reason = "both"
			} else {
				st.Action.Path = "/system#BF_WEB_BASE_URL"
			}
		}
		if st.Done = len(missing) == 0; st.Done {
			st.Text, st.Facts.Name = "The address of the server is set.", a.Host
		} else {
			st.Text = "Not set: " + strings.Join(missing, ", ") + ". The server answers with the address each phone asked for, which fails behind a proxy or another name."
		}
		add(st)
	}

	if on, err := s.pushHealth(ctx, at); on {
		st := SetupStep{Code: "setup.push", Done: err == nil, Text: "The notification relay answers.",
			Why:    "Notifications are switched on: the players who installed the app expect them.",
			Action: &Action{"open_notifications", "See the notifications", "/notifications"}}
		if err != nil {
			st.Text = "Notifications are switched on, but their relay does not answer."
		}
		add(st)
	}
	out.Ready = out.Done == len(out.Steps) && len(out.Unchecked) == 0
	return out
}

func setupAccounts(accs []*adminauth.Account) []SetupStep {
	var initial *adminauth.Account
	var owners, personal, without int64
	for _, a := range accs {
		if a.LoginKey == adminauth.DefaultLogin {
			initial = a
		}
		if a.Disabled || a.Role != adminauth.RoleOwner {
			continue
		}
		owners++
		if a.LoginKey != adminauth.DefaultLogin {
			personal++
		}
		if !a.HasTOTP() {
			without++
		}
	}
	active := initial != nil && !initial.Disabled
	pw := SetupStep{Code: "setup.password", Done: !active || !initial.MustChange, Text: "The first password is no longer in use.",
		Why: "The first password was written in the log of the server, where others may read it.", Action: &Action{"change_password", "Change the password", "/password"}}
	if !pw.Done {
		pw.Text = "The account created at the first startup still has its first password."
	}
	own := SetupStep{Code: "setup.owner", Done: personal > 0, Facts: Facts{Count: personal}, Text: "An owner has an account in their own name.",
		Why: "An account per person tells who did what, and one can be withdrawn without the others.", Action: &Action{"create_account", "Create my account", "/accounts/new"}}
	if !own.Done {
		own.Text = "No owner has an account in their own name."
	}
	ini := SetupStep{Code: "setup.initial_account", Done: !active, Text: "The account created at the first startup is disabled.",
		Why: "Its name is known to everyone: it is the first one an intruder tries.", Action: &Action{"open_accounts", "Disable it", "/accounts"}}
	if !ini.Done {
		ini.Text = "The account created at the first startup is still active."
		if !own.Done {
			ini.Facts.Reason = "owner_first" // the last owner cannot be disabled
		}
	}
	two := SetupStep{Code: "setup.two_factor", Done: owners > 0 && without == 0, Facts: Facts{Count: without, Total: owners}, Text: "Every owner signs in with a second step.",
		Why: "With a code from the phone, a stolen password is not enough to take the server.", Action: &Action{"open_two_factor", "Turn it on", "/two-factor"}}
	if !two.Done {
		two.Text = count(without, "owner") + " of " + itoa(owners) + " without a second step at sign-in."
	}
	return []SetupStep{pw, own, ini, two}
}
