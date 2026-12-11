package device

import (
	"bytes"
	"testing"
)

func TestSplitNALs(t *testing.T) {
	got := splitNALs([]byte{0, 0, 0, 1, 0x67, 1, 2, 0, 0, 0, 1, 0x68, 3, 0, 0, 1, 0x65, 0, 0, 3, 1})
	want := [][]byte{{0x67, 1, 2}, {0x68, 3}, {0x65, 0, 0, 3, 1}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Errorf("%d: got %v want %v", i, got[i], want[i])
		}
	}
}

func TestRefsAreStable(t *testing.T) {
	var r RefTable
	tree := func(nodes ...Node) *Tree { return &Tree{Windows: []Window{{Pkg: "a"}}, Nodes: nodes} }
	a := tree(Node{Class: "Button", Text: "登录"}, Node{Class: "Button", Text: "删除"}, Node{Class: "Button", Text: "删除"})
	r.Assign(a)
	b := tree(Node{Class: "TextView", Text: "新"}, Node{Class: "Button", Text: "登录", Bounds: [4]int{1, 2, 3, 4}}, Node{Class: "Button", Text: "删除"})
	r.Assign(b)
	if a.Nodes[0].Ref != b.Nodes[1].Ref || a.Nodes[1].Ref != b.Nodes[2].Ref {
		t.Fatalf("refs changed: %+v %+v", a.Nodes, b.Nodes)
	}
	if a.Nodes[1].Ref == a.Nodes[2].Ref || b.Nodes[0].Ref == a.Nodes[0].Ref {
		t.Fatal("refs are not unique")
	}
	c := tree(Node{Class: "Button", Text: "其它"})
	r.Assign(c)
	if c.Nodes[0].Ref == a.Nodes[2].Ref {
		t.Fatal("a removed element's ref was reused")
	}
}
