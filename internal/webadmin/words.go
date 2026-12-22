package webadmin

// The dates and the findings in the words of the dashboard, for the pages of the modules.

import (
	"bfserver/internal/diag"
	"bfserver/internal/web"
)

// Day writes a day in server time: "Mon 28 Dec".
func (c *Ctx) Day(unix int64) string { return c.day(unix) }

// Moment writes a day and a time in server time: "Mon 28 Dec at 00:00".
func (c *Ctx) Moment(unix int64) string { return c.moment(unix) }

// FindingRow writes a finding of the "To do" queue as the dashboard does.
func FindingRow(c *Ctx, f diag.Finding, now int64) web.Todo {
	row, _ := todoRow(c, f, now)
	return row
}
