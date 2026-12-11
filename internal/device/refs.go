package device

import (
	"fmt"
	"strings"
	"sync"
)

// Node is one element of the phone's UI.
type Node struct {
	Ref    string   `json:"ref"`
	Window int      `json:"w"`
	Depth  int      `json:"d"`
	Class  string   `json:"cls"`
	ID     string   `json:"id,omitempty"`
	Text   string   `json:"text,omitempty"`
	Desc   string   `json:"desc,omitempty"`
	Hint   string   `json:"hint,omitempty"`
	Bounds [4]int   `json:"b"`
	Flags  []string `json:"f"`
}

// Window of the phone's UI.
type Window struct {
	Type   string `json:"type"`
	Pkg    string `json:"pkg"`
	Title  string `json:"title"`
	Active bool   `json:"active"`
	Bounds [4]int `json:"bounds"`
}

// Tree is one snapshot of the UI.
type Tree struct {
	Pkg       string   `json:"pkg"`
	Windows   []Window `json:"windows"`
	Nodes     []Node   `json:"nodes"`
	Truncated bool     `json:"truncated"`
	Width     int      `json:"width"`
	Height    int      `json:"height"`
}

// Has reports whether the element carries a flag such as "clickable".
func (n *Node) Has(flag string) bool {
	for _, f := range n.Flags {
		if f == flag {
			return true
		}
	}
	return false
}

// Center of the element.
func (n *Node) Center() (int, int) {
	return (n.Bounds[0] + n.Bounds[2]) / 2, (n.Bounds[1] + n.Bounds[3]) / 2
}

// Label is the most descriptive text of the element.
func (n *Node) Label() string {
	for _, s := range []string{n.Text, n.Desc, n.Hint} {
		if s != "" {
			return s
		}
	}
	return ""
}

// identity stays the same while the element moves or changes state.
func (n *Node) identity(pkg string) string {
	return strings.Join([]string{pkg, n.Class, n.ID, n.Text, n.Desc}, "\x00")
}

// RefTable gives elements short names (e1, e2, ...) that stay valid across snapshots for as long as the
// element exists, so an agent can keep using a name it saw a few steps ago.
type RefTable struct {
	mu   sync.Mutex
	next int
	refs map[string]string // identity + occurrence -> ref
}

// Assign fills in the Ref of every node.
func (r *RefTable) Assign(t *Tree) {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[string]int{}
	now := make(map[string]string, len(t.Nodes))
	for i := range t.Nodes {
		n := &t.Nodes[i]
		pkg := ""
		if n.Window < len(t.Windows) {
			pkg = t.Windows[n.Window].Pkg
		}
		key := n.identity(pkg)
		seen[key]++
		key = fmt.Sprintf("%s\x00%d", key, seen[key])
		ref := r.refs[key]
		if ref == "" {
			r.next++
			ref = fmt.Sprintf("e%d", r.next)
		}
		now[key] = ref
		n.Ref = ref
	}
	r.refs = now
}
