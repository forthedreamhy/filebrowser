package users

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
)

// TeamScope returns the virtual team root. Reject ambiguous components rather
// than silently mapping a mistyped directory to another team's scope.
func TeamScope(scope string) (string, error) {
	if strings.ContainsAny(scope, "\\:\x00") {
		return "", fberrors.ErrTeamScope
	}
	for _, part := range strings.Split(scope, "/") {
		if part == "." || part == "" {
			continue
		}
		if part != strings.TrimSpace(part) || strings.HasSuffix(part, ".") {
			return "", fberrors.ErrTeamScope
		}
	}
	clean := path.Join("/", scope)
	if clean == "/" {
		return "", fberrors.ErrTeamScope
	}
	return clean, nil
}

// ScopedFs confines links inside a user's tree. Also check the team root and
// its ancestors, since a link there would redefine the tree itself.
func CheckTeamDirectory(root, scope string) error {
	clean, err := TeamScope(scope)
	if err != nil {
		return err
	}
	for _, part := range strings.Split(clean[1:], "/") {
		root = filepath.Join(root, part)
		info, err := os.Lstat(root)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fberrors.ErrTeamScope
		}
	}
	return nil
}
