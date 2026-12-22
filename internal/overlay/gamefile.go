package overlay

// A game file the server does not find. The forms read the tables and the archives of the game under
// the overlay; without them (new install, wrong folder) a page says which file is missing and which
// setting names its folder, instead of an internal error.

import (
	"errors"
	"io/fs"
	"path/filepath"

	"bfserver/internal/i18n"
	"bfserver/internal/storage"
)

// Settings that name the folders of the game files.
const (
	SettingMst     = "BF_MST_ROOT"
	SettingArchive = "BF_ARCHIVE_ROOT"
)

// ErrNoGameFile is a file of the game missing from its folder. errors.Is(err, fs.ErrNotExist) holds;
// its text is in the reader's language through i18n.Localize.
type ErrNoGameFile struct {
	File    string // "gacha_mst.json"
	Dir     string // the folder the server looked in
	Setting string // the environment variable that names the folder
}

func (e *ErrNoGameFile) msg() i18n.Msg {
	return tr.M("The server does not find %s in %s. Put this file of the game there, or correct the setting %s, then restart the server.", e.File, e.Dir, e.Setting)
}

func (e *ErrNoGameFile) Error() string { return e.msg().String() }

// Unwrap gives the text as an *i18n.Error, and fs.ErrNotExist.
func (e *ErrNoGameFile) Unwrap() []error {
	return []error{&i18n.Error{Msg: e.msg()}, fs.ErrNotExist}
}

// missingFile returns an *ErrNoGameFile when file is not in dir, otherwise err: a file that exists but
// cannot be read is another problem.
func missingFile(setting, dir, file string, err error) error {
	if _, serr := storage.Stat(filepath.Join(dir, file)); errors.Is(serr, fs.ErrNotExist) {
		return &ErrNoGameFile{File: file, Dir: dir, Setting: setting}
	}
	return err
}

// archiveFile is archiveBase with the reason when there is nothing to read.
func (s *Service) archiveFile(name string) ([]byte, error) {
	if b := s.archiveBase(name); b != nil {
		return b, nil
	}
	return nil, missingFile(SettingArchive, s.cfg.ArchiveRoot, name, errors.New("the image's "+name+" cannot be read"))
}

// GameTable returns why the server cannot read a table of the game (an *ErrNoGameFile when the file is
// missing); nil: it can.
func (s *Service) GameTable(table string) error {
	_, err := s.mstFile(table)
	return err
}

// mstFile is mstBase with an *ErrNoGameFile for a missing table.
func (s *Service) mstFile(table string) ([]byte, error) {
	b, err := s.mstBase(table)
	if err != nil {
		err = missingFile(SettingMst, s.cfg.MstRoot, table, err)
	}
	return b, err
}
