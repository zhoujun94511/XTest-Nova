package artifactcatalog

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
)

var (
	kindPattern    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,39}$`)
	sessionPattern = regexp.MustCompile(`^\d{8}_\d{6}(?:_\d+)?$`)
)

const maxFilesPerSession = 500

type Session struct {
	Package  string    `json:"package"`
	Kind     string    `json:"kind"`
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	Modified time.Time `json:"modified"`
	Files    []File    `json:"files"`
}

type File struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type Catalog struct{ root string }

func New(root string) *Catalog { return &Catalog{root: filepath.Clean(root)} }

func (c *Catalog) List(packageName, kind string, limit int) ([]Session, error) {
	if packageName != "" && !sessionpolicy.ValidPackage(packageName) {
		return nil, errors.New("invalid package filter")
	}
	if kind != "" && !kindPattern.MatchString(kind) {
		return nil, errors.New("invalid artifact kind filter")
	}
	if limit < 1 || limit > 200 {
		return nil, errors.New("limit must be between 1 and 200")
	}
	packages, err := c.childDirectories(c.root)
	if os.IsNotExist(err) {
		return []Session{}, nil
	}
	if err != nil {
		return nil, err
	}
	var candidates []Session
	for _, pkg := range packages {
		if !sessionpolicy.ValidPackage(pkg) || packageName != "" && pkg != packageName {
			continue
		}
		kinds, readErr := c.childDirectories(filepath.Join(c.root, pkg))
		if readErr != nil {
			continue
		}
		for _, artifactKind := range kinds {
			if !kindPattern.MatchString(artifactKind) || kind != "" && artifactKind != kind {
				continue
			}
			sessions, sessionErr := c.childDirectories(filepath.Join(c.root, pkg, artifactKind))
			if sessionErr != nil {
				continue
			}
			for _, name := range sessions {
				if !sessionPattern.MatchString(name) {
					continue
				}
				path := filepath.Join(c.root, pkg, artifactKind, name)
				info, statErr := os.Lstat(path)
				if statErr != nil || info.Mode()&os.ModeSymlink != 0 {
					continue
				}
				candidates = append(candidates, Session{Package: pkg, Kind: artifactKind, Name: name, Path: filepath.ToSlash(path), Modified: info.ModTime().UTC()})
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Modified.Equal(candidates[j].Modified) {
			return candidates[i].Path > candidates[j].Path
		}
		return candidates[i].Modified.After(candidates[j].Modified)
	})
	result := make([]Session, 0, min(limit, len(candidates)))
	for _, session := range candidates {
		files, err := listFiles(session.Path)
		if err != nil {
			continue
		}
		session.Files = files
		result = append(result, session)
		if len(result) == limit {
			break
		}
	}
	return result, nil
}

func (c *Catalog) childDirectories(parent string) ([]string, error) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && !strings.Contains(entry.Name(), string(filepath.Separator)) {
			result = append(result, entry.Name())
		}
	}
	return result, nil
}

func listFiles(directory string) ([]File, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	result := make([]File, 0, len(entries))
	addFile := func(entry os.DirEntry, name string) {
		if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return
		}
		info, err := entry.Info()
		if err != nil {
			return
		}
		path := filepath.Join(directory, name)
		result = append(result, File{Name: filepath.ToSlash(name), Path: filepath.ToSlash(path), Size: info.Size()})
	}
	for _, entry := range entries {
		if len(result) >= maxFilesPerSession {
			break
		}
		addFile(entry, entry.Name())
	}
	for _, entry := range entries {
		if len(result) >= maxFilesPerSession {
			break
		}
		if !entry.IsDir() || !(strings.HasPrefix(entry.Name(), "crash_") || strings.HasPrefix(entry.Name(), "anr_")) {
			continue
		}
		files, err := os.ReadDir(filepath.Join(directory, entry.Name()))
		if err != nil {
			continue
		}
		for _, file := range files {
			if len(result) == maxFilesPerSession {
				break
			}
			addFile(file, filepath.Join(entry.Name(), file.Name()))
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}
