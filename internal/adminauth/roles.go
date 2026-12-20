package adminauth

// Roles and permissions of admin accounts (docs/web.md, matrix of the plan § 3.1).

import "bfserver/internal/i18n"

// Role is the role of an account (column role).
type Role string

const (
	RoleOwner  Role = "owner"  // owner: everything, including admin accounts
	RoleEditor Role = "editor" // editor: players and content, log
	RoleViewer Role = "viewer" // viewer: read-only
)

// Roles lists the roles, from the most powerful to the most restricted.
var Roles = []Role{RoleOwner, RoleEditor, RoleViewer}

// Valid reports whether the role is known.
func (r Role) Valid() bool { return r == RoleOwner || r == RoleEditor || r == RoleViewer }

// Label is the name of the role shown in the admin (an unknown role: its code, which is not a
// msgid and shows as it is).
func (r Role) Label() i18n.Msg {
	switch r {
	case RoleOwner:
		return tr.N("Owner")
	case RoleEditor:
		return tr.N("Editor")
	case RoleViewer:
		return tr.N("Viewer")
	}
	return i18n.Msg{Domain: tr, ID: string(r)}
}

// Description is what the role allows, in one sentence.
func (r Role) Description() i18n.Msg {
	switch r {
	case RoleOwner:
		return tr.N("Everything, including the admin accounts, the deletion of players and the restart.")
	case RoleEditor:
		return tr.N("Edits the players and the game content, reads the log; does not manage the admin accounts.")
	case RoleViewer:
		return tr.N("Reads the dashboard, the players, the content and the configuration, without changing anything.")
	}
	return i18n.Msg{}
}

// Permission is a right, checked by the interface and by every write.
type Permission string

const (
	PermView          Permission = "view"           // dashboard, players, content, calendar, overlay
	PermConfig        Permission = "configuration"  // configuration (secrets masked)
	PermAudit         Permission = "audit"          // audit log
	PermAuditPurge    Permission = "audit.purge"    // purge of old log entries
	PermPlayersWrite  Permission = "players.write"  // currencies, units, items, gifts, account, session
	PermPlayersExport Permission = "players.export" // export of a player's data
	PermPlayersDelete Permission = "players.delete" // deletion of a player
	PermContentWrite  Permission = "content.write"  // overlay, announcements, texts, bulk gifts
	PermImport        Permission = "import"         // import of a complete bundle, rollback to a version
	PermRestart       Permission = "restart"        // server restart
	PermAccounts      Permission = "accounts"       // admin accounts and other people's sessions
	// PermMCPKeys covers the keys of the admin MCP server (batch 131, docs/web/mcp.md).
	PermMCPKeys Permission = "mcp.keys"
	// PermBackups covers the backup settings and the requests to the bfbackup agent
	// (docs/web/backups.md): the destination and its secrets.
	PermBackups Permission = "backups"
	// PermImageGen covers the image generation settings (docs/web/imagegen.md): the provider
	// key, the models, their prices and the monthly cap.
	PermImageGen Permission = "imagegen"
	// PermWorkshopGenerate allows generating images with a paid provider and deleting the
	// candidates (docs/web/imagegen.md): each job costs money, within the monthly cap.
	PermWorkshopGenerate Permission = "workshop.generate"
)

// matrix holds the permissions of each role.
var matrix = map[Role]map[Permission]bool{
	RoleOwner: {
		PermView: true, PermConfig: true, PermAudit: true, PermAuditPurge: true,
		PermPlayersWrite: true, PermPlayersExport: true, PermPlayersDelete: true,
		PermContentWrite: true, PermImport: true, PermRestart: true, PermAccounts: true,
		PermMCPKeys: true, PermBackups: true, PermImageGen: true, PermWorkshopGenerate: true,
	},
	RoleEditor: {
		PermView: true, PermConfig: true, PermAudit: true,
		PermPlayersWrite: true, PermPlayersExport: true,
		PermContentWrite: true, PermImport: true, PermWorkshopGenerate: true,
	},
	RoleViewer: {
		PermView: true, PermConfig: true,
	},
}

// Can reports whether the role has this permission. An unknown role has no permission.
func (r Role) Can(p Permission) bool { return matrix[r][p] }
