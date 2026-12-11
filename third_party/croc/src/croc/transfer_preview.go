package croc

import (
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
	"github.com/rivo/uniseg"
	"golang.org/x/term"
)

const (
	maxPreviewRows      = 16
	maxPreviewDepth     = 4
	maxPreviewWidth     = 88
	maxPreviewNameBytes = 256
)

type previewEntry struct {
	Name      string `json:"n"`
	Depth     int    `json:"d,omitempty"`
	Directory bool   `json:"dir,omitempty"`
	Packed    bool   `json:"zip,omitempty"`
	More      bool   `json:"more,omitempty"`
}

type transferPreview struct {
	Entries    []previewEntry `json:"entries,omitempty"`
	Files      int            `json:"files"`
	Folders    int            `json:"folders"`
	Archives   int            `json:"archives,omitempty"`
	Bytes      int64          `json:"bytes"`
	Unverified bool           `json:"unverified,omitempty"`
}

type previewNode struct {
	name      string
	directory bool
	more      bool
	children  []*previewNode
}

type previewTree struct {
	roots []*previewNode
	count int
}

// add retains only a bounded prefix of the directory tree. Counts are tracked
// separately so that omitted entries do not require additional tree nodes.
func (t *previewTree) add(name string, directory bool) {
	if t.count >= maxPreviewRows {
		return
	}
	name = strings.Trim(path.Clean(filepath.ToSlash(name)), "/")
	if name == "" || name == "." {
		return
	}
	children := &t.roots
	for depth := 0; depth < maxPreviewDepth; depth++ {
		component, rest, more := strings.Cut(name, "/")
		isDir := more || directory
		var node *previewNode
		for _, child := range *children {
			if child.name == component && child.directory == isDir {
				node = child
				break
			}
		}
		if node == nil {
			if t.count >= maxPreviewRows {
				return
			}
			node = &previewNode{name: component, directory: isDir}
			*children = append(*children, node)
			t.count++
		}
		if !more {
			return
		}
		if depth == maxPreviewDepth-1 {
			node.more = true
			return
		}
		children = &node.children
		name = rest
	}
}

func (t *previewTree) entries() []previewEntry {
	rows := make([]previewEntry, 0, t.count)
	var visit func([]*previewNode, int)
	visit = func(nodes []*previewNode, depth int) {
		for _, node := range nodes {
			rows = append(rows, previewEntry{Name: previewText(node.name, 64), Depth: depth, Directory: node.directory, More: node.more})
			visit(node.children, depth+1)
		}
	}
	visit(t.roots, 0)
	return rows
}

// previewText bounds both terminal columns and encoded length, and prevents
// filenames or peer metadata from injecting terminal control sequences.
func previewText(value string, width int) string {
	if width < 1 {
		return ""
	}
	var safe strings.Builder
	truncated := false
	for _, r := range value {
		if !unicode.IsPrint(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			r = '?'
		}
		if safe.Len()+utf8.RuneLen(r) > maxPreviewNameBytes {
			truncated = true
			break
		}
		safe.WriteRune(r)
	}
	value = safe.String()
	if !truncated && uniseg.StringWidth(value) <= width {
		return value
	}
	g := uniseg.NewGraphemes(value)
	var result strings.Builder
	used := 0
	for g.Next() {
		part := g.Str()
		columns := g.Width()
		if used+columns > width-1 || result.Len()+len(part) > maxPreviewNameBytes-3 {
			break
		}
		result.WriteString(part)
		used += columns
	}
	return result.String() + "…"
}

type archivePreviewBuilder struct {
	tree    previewTree
	files   int
	folders int
}

func (b *archivePreviewBuilder) add(name string, directory bool) {
	if directory {
		b.folders++
	} else {
		b.files++
	}
	b.tree.add(name, directory)
}

func (b *archivePreviewBuilder) finish() *transferPreview {
	rows := b.tree.entries()
	if len(rows) > 0 {
		rows[0].Packed = true
	}
	return &transferPreview{Entries: rows, Files: b.files, Folders: b.folders, Archives: 1}
}

func transferSize(files []FileInfo) int64 {
	var total int64
	for _, file := range files {
		if file.Size > math.MaxInt64-total {
			return math.MaxInt64
		}
		if file.Size > 0 {
			total += file.Size
		}
	}
	return total
}

func buildTransferPreview(files, folders []FileInfo, folderCount int) transferPreview {
	preview := transferPreview{Bytes: transferSize(files)}
	var tree previewTree
	for _, file := range files {
		if file.TempFile {
			preview.Archives++
			if packed := file.packedPreview; packed != nil {
				preview.Files += packed.Files
				preview.Folders += packed.Folders
				remaining := maxPreviewRows - len(preview.Entries)
				preview.Entries = append(preview.Entries, packed.Entries[:min(remaining, len(packed.Entries))]...)
				continue
			}
		}
		preview.Files++
		if tree.count < maxPreviewRows {
			tree.add(path.Join(filepath.ToSlash(file.FolderRemote), file.Name), false)
		}
	}
	for _, folder := range folders {
		tree.add(folder.FolderRemote, true)
	}
	rows := tree.entries()
	visibleFolders := 0
	for _, row := range rows {
		if row.Directory {
			visibleFolders++
		}
	}
	preview.Folders += max(folderCount, visibleFolders)
	remaining := maxPreviewRows - len(preview.Entries)
	preview.Entries = append(preview.Entries, rows[:min(remaining, len(rows))]...)
	return preview
}

func approvalPreviewWidth() int {
	width, _, err := term.GetSize(int(os.Stderr.Fd()))
	if err != nil {
		return maxPreviewWidth
	}
	return max(24, min(width, maxPreviewWidth))
}

func writeTransferPreview(w io.Writer, preview transferPreview, sendingText bool, width int) {
	width = max(24, min(width, maxPreviewWidth))
	if sendingText {
		fmt.Fprintf(w, "Text message (%s)\n", utils.ByteCountDecimal(preview.Bytes))
		return
	}
	fmt.Fprintf(w, "Transfer: %d files, %d folders (%s)\n", max(0, preview.Files), max(0, preview.Folders), utils.ByteCountDecimal(preview.Bytes))
	if preview.Archives > 0 {
		fmt.Fprintf(w, "ZIP: %d packed archive(s); size includes ZIP packaging\n", preview.Archives)
	}
	if preview.Unverified {
		fmt.Fprintln(w, "ZIP contents preview supplied by sender; not verified yet")
	}
	shownFiles, shownFolders := 0, 0
	for _, entry := range preview.Entries[:min(len(preview.Entries), maxPreviewRows)] {
		if entry.Depth < 0 || entry.Depth >= maxPreviewDepth {
			continue
		}
		prefix := strings.Repeat("  ", entry.Depth+1)
		suffix := ""
		if entry.Directory {
			suffix = "/"
			shownFolders++
		} else {
			shownFiles++
		}
		if entry.Packed {
			suffix += " [ZIP]"
		}
		if entry.Directory && entry.More {
			suffix += " …"
		}
		fmt.Fprintln(w, prefix+previewText(entry.Name, width-len(prefix)-len(suffix))+suffix)
	}
	hiddenFiles := max(0, max(0, preview.Files)-shownFiles)
	hiddenFolders := max(0, max(0, preview.Folders)-shownFolders)
	if hiddenFiles > 0 || hiddenFolders > 0 {
		fmt.Fprintf(w, "  … %d more files, %d more folders\n", hiddenFiles, hiddenFolders)
	}
}
