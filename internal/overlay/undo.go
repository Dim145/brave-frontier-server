package overlay

import "context"

// UndoChange returns the change that undoes the last write of path: its previous version, or
// its deletion when that write created the file. baseSHA is the hash the user saw after the
// write ("": the write deleted the file); another write since is a *ConflictError.
func (s *Service) UndoChange(ctx context.Context, path, baseSHA string) (Change, error) {
	vs, err := s.Versions(ctx, path, 2)
	if err != nil {
		return Change{}, err
	}
	if len(vs) == 0 || vs[0].SHA != baseSHA {
		return Change{}, &ConflictError{Paths: []string{path}}
	}
	if len(vs) == 1 {
		return Change{Path: path, Delete: true, BaseSHA: baseSHA}, nil
	}
	v, err := s.Version(ctx, vs[1].ID)
	if err != nil {
		return Change{}, err
	}
	if v == nil {
		return Change{}, &ConflictError{Paths: []string{path}}
	}
	return v.Change(baseSHA)
}
