package admincore

// Player "username + password" accounts (Go extension, docs/accounts.md): read, new
// password (given or generated), new username, deletion. The password is never logged;
// when the server generates it, it is returned only once.

import (
	"context"
	"errors"

	"bfserver/internal/db"
	"bfserver/internal/playeraccount"
)

// Rejections for player accounts.
var (
	ErrNoAccount          = &Error{StatusNotFound, "no_account", tr.N("this player has no (username) account")}
	ErrUnknownAccountName = &Error{StatusNotFound, "no_account", tr.N("no account has this username")}
	ErrAccountNameTaken   = &Error{StatusConflict, "username_taken", tr.N("username already taken (case-insensitive)")}
	ErrBadAccountName     = &Error{StatusInvalid, "bad_username", tr.N("invalid username: 3 to 16 characters [A-Za-z0-9_-], including a letter")}
)

// accountError turns storage rejections into admin rejections.
func accountError(err error) error {
	switch {
	case errors.Is(err, playeraccount.ErrNoAccount):
		return ErrNoAccount
	case errors.Is(err, playeraccount.ErrUsernameTaken):
		return ErrAccountNameTaken
	case errors.Is(err, playeraccount.ErrNoPlayer):
		return ErrNoPlayer
	}
	return err
}

// PlayerAccount returns the account of an existing player; ErrNoPlayer, ErrNoAccount otherwise.
func (s *Service) PlayerAccount(ctx context.Context, id string) (*playeraccount.Account, error) {
	if _, err := s.PlayerName(ctx, id); err != nil {
		return nil, err
	}
	acc, err := playeraccount.Get(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	if acc == nil {
		return nil, ErrNoAccount
	}
	return acc, nil
}

// FindAccount returns the account of a username (case-insensitive); ErrBadAccountName,
// ErrUnknownAccountName otherwise.
func (s *Service) FindAccount(ctx context.Context, username string) (*playeraccount.Account, error) {
	_, key, ok := playeraccount.NormalizeUsername(username)
	if !ok {
		return nil, ErrBadAccountName
	}
	acc, err := playeraccount.FindByUsername(ctx, s.db, key)
	if err != nil {
		return nil, err
	}
	if acc == nil {
		return nil, ErrUnknownAccountName
	}
	return acc, nil
}

// SetAccountPassword sets a new password for the player's account, given (password) or
// generated (generate); the attempt lock is lifted. Audited (action
// players.account.password.reset), without the password. Returns the account and, if it was
// generated, the password (to show only once).
func (s *Service) SetAccountPassword(ctx context.Context, actor Actor, id, password string, generate bool, reason string) (*playeraccount.Account, string, error) {
	c := &change{actor: actor, action: "players.account.password.reset", kind: "player", target: id,
		summary: tr.N("new password of the username account"), after: map[string]any{"generated": generate, "reason": truncate(reason, 200)}}
	var err error
	switch {
	case generate == (password != ""):
		err = invalid("bad_request", tr.N("exactly one of \"password\" or \"generate\""))
	case generate:
		password = playeraccount.NewPassword()
	case errors.Is(playeraccount.CheckNewPassword(password), playeraccount.ErrPasswordRule):
		err = invalid("bad_password", tr.N("password: 8 to 32 printable ASCII characters, without spaces"))
	}
	var acc *playeraccount.Account
	if err == nil {
		acc, err = s.PlayerAccount(ctx, id)
	}
	if err == nil && !playeraccount.ValidPassword(password) {
		// Review 127 (2-04): the list of common passwords applies to players too.
		err = invalid("common_password", tr.N("password too common: choose another one"))
	}
	if err != nil {
		s.refused(ctx, c, err)
		return acc, "", err
	}
	c.after.(map[string]any)["username"] = acc.Username
	// The PBKDF2 derivation, which is slow, before the transaction.
	hash, ok := playeraccount.HashPassword(password, s.passwordIterations())
	if !ok {
		s.refused(ctx, c, ErrKdfBusy)
		return acc, "", ErrKdfBusy
	}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		if err := accountError(playeraccount.SetPassword(ctx, tx, id, "", hash, s.now().Unix())); err != nil {
			return err
		}
		// Review ACC-2: a page token opened before the reset no longer changes the account.
		return playeraccount.RevokePageTokens(ctx, tx, id)
	})
	if err != nil {
		return acc, "", err
	}
	if generate {
		return acc, password, nil
	}
	return acc, "", nil
}

// RenameAccount sets a new username for the player's account (unique, case-insensitive).
// Audited (action players.account.rename). Returns the previous account and the username
// kept.
func (s *Service) RenameAccount(ctx context.Context, actor Actor, id, username, reason string) (*playeraccount.Account, string, error) {
	c := &change{actor: actor, action: "players.account.rename", kind: "player", target: id,
		summary: tr.N("new username"), after: map[string]any{"reason": truncate(reason, 200)}}
	display, key, ok := playeraccount.NormalizeUsername(username)
	if !ok {
		s.refused(ctx, c, ErrBadAccountName)
		return nil, "", ErrBadAccountName
	}
	acc, err := s.PlayerAccount(ctx, id)
	if err != nil {
		s.refused(ctx, c, err)
		return nil, "", err
	}
	c.before = map[string]any{"username": acc.Username}
	c.after = map[string]any{"username": display, "reason": truncate(reason, 200)}
	c.summary = tr.M("username %s → %s", acc.Username, display)
	err = s.write(ctx, c, func(tx *db.Tx) error {
		return accountError(playeraccount.Rename(ctx, tx, id, display, key, "", s.now().Unix()))
	})
	return acc, display, err
}

// DeleteAccount deletes the player's username account; the player keeps their game and can
// create a new one from the Account page. Audited (action players.account.delete).
// Returns the deleted account.
func (s *Service) DeleteAccount(ctx context.Context, actor Actor, id, reason string) (*playeraccount.Account, error) {
	c := &change{actor: actor, action: "players.account.delete", kind: "player", target: id,
		summary: tr.N("deletion of the username account")}
	if reason != "" {
		c.after = map[string]any{"reason": truncate(reason, 200)}
	}
	acc, err := s.PlayerAccount(ctx, id)
	if err != nil {
		s.refused(ctx, c, err)
		return nil, err
	}
	c.before = map[string]any{"username": acc.Username}
	c.summary = tr.M("deletion of the username account %s", acc.Username)
	err = s.write(ctx, c, func(tx *db.Tx) error {
		deleted, err := playeraccount.Delete(ctx, tx, id)
		if err == nil && !deleted {
			err = ErrNoAccount
		}
		if err == nil {
			// Review ACC-2: a page token opened before could create a new account.
			err = playeraccount.RevokePageTokens(ctx, tx, id)
		}
		return err
	})
	return acc, err
}
