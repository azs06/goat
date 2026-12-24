package workspace

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ignoreFilter reports workspace paths that .gitignore excludes, so searches skip build
// output and dependencies. In a git repository git itself decides; elsewhere the root
// .gitignore is read with the common subset of its syntax.
type ignoreFilter struct {
	// files and dirs are what git lists as tracked or not ignored, with forward slashes
	// as git and workspaceRelativePath write them; nil outside git.
	files, dirs map[string]bool
	patterns    []ignorePattern
}

type ignorePattern struct {
	glob     string
	anchored bool
	dirOnly  bool
}

// ignoreFilterOverride, when set, replaces the filter; tests use it.
var ignoreFilterOverride *ignoreFilter

func loadIgnoreFilter() *ignoreFilter {
	if ignoreFilterOverride != nil {
		return ignoreFilterOverride
	}
	filter := &ignoreFilter{}
	cmd := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Env = CommandEnvironment(os.Environ())
	if out, err := cmd.Output(); err == nil {
		filter.files, filter.dirs = map[string]bool{}, map[string]bool{".": true}
		for _, entry := range bytes.Split(out, []byte{0}) {
			if len(entry) == 0 {
				continue
			}
			rel := string(entry)
			filter.files[rel] = true
			for dir := path.Dir(rel); dir != "." && !filter.dirs[dir]; dir = path.Dir(dir) {
				filter.dirs[dir] = true
			}
		}
		return filter
	}

	data, err := os.ReadFile(".gitignore")
	if err != nil {
		return filter
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		pattern := ignorePattern{}
		if strings.HasSuffix(line, "/") {
			pattern.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if strings.Contains(line, "/") {
			pattern.anchored = true
			line = strings.TrimPrefix(line, "/")
		}
		pattern.glob = line
		filter.patterns = append(filter.patterns, pattern)
	}
	return filter
}

// ignored reports whether the workspace-relative path is excluded.
func (f *ignoreFilter) ignored(rel string, isDir bool) bool {
	if f == nil || rel == "." {
		return false
	}
	slashed := filepath.ToSlash(rel)
	if f.files != nil {
		if isDir {
			return !f.dirs[slashed]
		}
		return !f.files[slashed]
	}
	for _, pattern := range f.patterns {
		if pattern.dirOnly && !isDir {
			continue
		}
		if pattern.anchored {
			if ok, _ := filepath.Match(pattern.glob, slashed); ok {
				return true
			}
			continue
		}
		if ok, _ := filepath.Match(pattern.glob, filepath.Base(rel)); ok {
			return true
		}
	}
	return false
}

// lineMatcher builds the test grep_files applies to each line.
func lineMatcher(query string, regex, caseSensitive bool) (func(string) bool, error) {
	if regex {
		if !caseSensitive {
			query = "(?i)" + query
		}
		re, err := regexp.Compile(query)
		if err != nil {
			return nil, fmt.Errorf("invalid regular expression: %w", err)
		}
		return re.MatchString, nil
	}
	if caseSensitive {
		return func(line string) bool { return strings.Contains(line, query) }, nil
	}
	lowered := strings.ToLower(query)
	return func(line string) bool { return strings.Contains(strings.ToLower(line), lowered) }, nil
}

// matchesGlob reports whether a file passes grep_files' glob: a pattern with a slash is
// matched against the workspace path, one without against the file name.
func matchesGlob(glob, rel string) bool {
	if glob == "" {
		return true
	}
	target := filepath.Base(rel)
	if strings.Contains(glob, "/") {
		target = filepath.ToSlash(rel)
	}
	ok, _ := filepath.Match(glob, target)
	return ok
}

// ReadFileLines returns lines offset through offset+limit-1 (1-based) of a file of any
// size, and how many lines the file has. limit 0 reads to the end.
func ReadFileLines(filePath string, offset, limit int) (text string, first, last, total int, err error) {
	resolvedPath, _, err := ResolvePath(filePath)
	if err != nil {
		return "", 0, 0, 0, err
	}
	file, err := os.Open(resolvedPath)
	if err != nil {
		return "", 0, 0, 0, err
	}
	defer file.Close()
	if info, err := file.Stat(); err == nil && info.IsDir() {
		return "", 0, 0, 0, fmt.Errorf("%s is a directory; use read_dir or tree_dir", filepath.Clean(filePath))
	}

	offset = max(offset, 1)
	var b strings.Builder
	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadString('\n')
		if line != "" {
			total++
			if total >= offset && (limit <= 0 || total < offset+limit) {
				if first == 0 {
					first = total
				}
				last = total
				b.WriteString(line)
			}
		}
		if readErr != nil {
			break
		}
	}
	if first == 0 && total > 0 {
		return "", 0, 0, total, fmt.Errorf("%s has %d line(s); offset %d is past the end", filepath.Clean(filePath), total, offset)
	}
	return strings.TrimSuffix(b.String(), "\n"), first, last, total, nil
}

const defaultFindLimit = 200

const defaultGrepLimit = 100

const defaultTreeLimit = 200

const maxSearchFileSize = 1 << 20

var errSearchLimitReached = errors.New("search limit reached")

func shouldSkipDir(name string) bool {
	return name == ".git" || IsStateDirName(name)
}

// skipUnreadable lets a recursive search continue past entries it cannot read, such as
// directories without permission. Only a failure on the search root is an error.
func skipUnreadable(path, root string, d fs.DirEntry, walkErr error) error {
	if path == root {
		return walkErr
	}
	if d != nil && d.IsDir() {
		return filepath.SkipDir
	}
	return nil
}

// ReadDir lists a workspace directory's entries, directories marked with a trailing
// slash.
func ReadDir(dirPath string) ([]string, error) {
	resolvedPath, _, err := ResolvePath(dirPath)
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(resolvedPath)
	if err != nil {
		return nil, err
	}

	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// TreeDir lists a directory tree up to limit entries and reports whether it stopped
// at the limit.
func TreeDir(rootPath string, limit int) ([]string, bool, error) {
	if limit <= 0 {
		limit = defaultTreeLimit
	}

	resolvedRoot, relRoot, err := ResolvePath(rootPath)
	if err != nil {
		return nil, false, err
	}

	info, err := os.Stat(resolvedRoot)
	if err != nil {
		return nil, false, err
	}
	if !info.IsDir() {
		return nil, false, fmt.Errorf("%s is not a directory", filepath.Clean(rootPath))
	}

	rootLabel := filepath.ToSlash(relRoot)
	if rootLabel == "." {
		rootLabel = "."
	}
	lines := []string{rootLabel + "/"}
	truncated := false

	ignore := loadIgnoreFilter()
	var walk func(string, string) error
	walk = func(dirPath, prefix string) error {
		entries, err := os.ReadDir(dirPath)
		if err != nil {
			return err
		}

		filtered := make([]os.DirEntry, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() && (shouldSkipDir(entry.Name()) || inProtectedDir(filepath.Join(dirPath, entry.Name()))) {
				continue
			}
			if rel, err := workspaceRelativePath(filepath.Join(dirPath, entry.Name())); err == nil && ignore.ignored(rel, entry.IsDir()) {
				continue
			}
			filtered = append(filtered, entry)
		}
		sort.Slice(filtered, func(i, j int) bool {
			return filtered[i].Name() < filtered[j].Name()
		})

		for i, entry := range filtered {
			connector := "├── "
			nextPrefix := prefix + "│   "
			if i == len(filtered)-1 {
				connector = "└── "
				nextPrefix = prefix + "    "
			}

			name := entry.Name()
			if entry.IsDir() {
				name += "/"
			}
			lines = append(lines, prefix+connector+name)
			if len(lines) >= limit {
				truncated = true
				return errSearchLimitReached
			}
			if entry.IsDir() {
				line := len(lines) - 1
				if err := walk(filepath.Join(dirPath, entry.Name()), nextPrefix); errors.Is(err, errSearchLimitReached) {
					return err
				} else if err != nil {
					// Keep listing the rest of the tree past directories that cannot be read.
					lines[line] += " [unreadable]"
				}
			}
		}

		return nil
	}

	err = walk(resolvedRoot, "")
	if errors.Is(err, errSearchLimitReached) {
		err = nil
	}
	if err != nil {
		return nil, false, err
	}

	return lines, truncated, nil
}

func hasGlobMeta(pattern string) bool {
	return strings.ContainsAny(pattern, "*?[")
}

func matchesPattern(pattern, fileName, relPath string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return true
	}

	candidates := []string{fileName, relPath, filepath.ToSlash(relPath)}
	for _, candidate := range candidates {
		matched, err := filepath.Match(pattern, candidate)
		if err == nil && matched {
			return true
		}
	}

	if !hasGlobMeta(pattern) {
		normalizedPattern := strings.ToLower(pattern)
		for _, candidate := range candidates {
			if strings.Contains(strings.ToLower(candidate), normalizedPattern) {
				return true
			}
		}
	}

	return false
}

// FindFiles finds files by name; unless includeIgnored is set, files .gitignore
// excludes are skipped.
func FindFiles(rootPath, pattern string, limit int, includeIgnored bool) ([]string, bool, error) {
	if limit <= 0 {
		limit = defaultFindLimit
	}

	resolvedRoot, _, err := ResolvePath(rootPath)
	if err != nil {
		return nil, false, err
	}

	var ignore *ignoreFilter
	if !includeIgnored {
		ignore = loadIgnoreFilter()
	}
	var matches []string
	err = filepath.WalkDir(resolvedRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return skipUnreadable(path, resolvedRoot, d, walkErr)
		}
		relPath, err := workspaceRelativePath(path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if shouldSkipDir(d.Name()) || (path != resolvedRoot && ignore.ignored(relPath, true)) || inProtectedDir(path) {
				return filepath.SkipDir
			}
			return nil
		}
		if ignore.ignored(relPath, false) {
			return nil
		}
		if !matchesPattern(pattern, d.Name(), relPath) {
			return nil
		}

		matches = append(matches, relPath)
		if len(matches) >= limit {
			return errSearchLimitReached
		}
		return nil
	})

	truncated := false
	if errors.Is(err, errSearchLimitReached) {
		truncated = true
		err = nil
	}
	if err != nil {
		return nil, false, err
	}

	sort.Strings(matches)
	return matches, truncated, nil
}

// GrepOptions configures GrepFiles.
type GrepOptions struct {
	Query          string
	CaseSensitive  bool
	Regex          bool   // Query is a Go regular expression rather than plain text.
	Glob           string // Limits the files searched, such as *.go or cmd/*.go.
	IncludeIgnored bool   // Also search files .gitignore excludes.
	Limit          int    // Maximum matches; zero means the default.
}

// GrepFiles searches file contents line by line. Unless IncludeIgnored is set,
// files .gitignore excludes are skipped.
func GrepFiles(rootPath string, opts GrepOptions) ([]string, bool, error) {
	query := strings.TrimSpace(opts.Query)
	if query == "" {
		return nil, false, fmt.Errorf("missing query")
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultGrepLimit
	}

	resolvedRoot, _, err := ResolvePath(rootPath)
	if err != nil {
		return nil, false, err
	}
	matchLine, err := lineMatcher(query, opts.Regex, opts.CaseSensitive)
	if err != nil {
		return nil, false, err
	}
	var ignore *ignoreFilter
	if !opts.IncludeIgnored {
		ignore = loadIgnoreFilter()
	}

	var matches []string
	err = filepath.WalkDir(resolvedRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return skipUnreadable(path, resolvedRoot, d, walkErr)
		}
		relPath, err := workspaceRelativePath(path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if shouldSkipDir(d.Name()) || (path != resolvedRoot && ignore.ignored(relPath, true)) || inProtectedDir(path) {
				return filepath.SkipDir
			}
			return nil
		}
		if ignore.ignored(relPath, false) || !matchesGlob(opts.Glob, relPath) {
			return nil
		}

		// Symlinks may point outside the workspace, so their targets are not searched,
		// and files holding credentials are never shown.
		if d.Type()&fs.ModeSymlink != 0 || isSecretFileName(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if !info.Mode().IsRegular() || info.Size() > maxSearchFileSize {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if bytes.IndexByte(data, 0) >= 0 {
			return nil
		}

		scanner := bufio.NewScanner(bytes.NewReader(data))
		scanner.Buffer(make([]byte, 1024), maxSearchFileSize)
		lineNumber := 0
		for scanner.Scan() {
			lineNumber++
			line := scanner.Text()
			if !matchLine(line) {
				continue
			}

			matches = append(matches, fmt.Sprintf("%s:%d:%s", relPath, lineNumber, line))
			if len(matches) >= limit {
				return errSearchLimitReached
			}
		}
		return nil
	})

	truncated := false
	if errors.Is(err, errSearchLimitReached) {
		truncated = true
		err = nil
	}
	if err != nil {
		return nil, false, err
	}

	return matches, truncated, nil
}
