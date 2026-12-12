package miniber

import (
	"bytes"
	"iter"
)

// Nodes is a read-only list of nodes: what the decoder returns, and the inner nodes of a
// constructed node. Nodes don't change once made: to change a tree, build a new one with the
// functions that build nodes, or with Node.WithNodes and Node.WithContents.
//
// All the methods accept a nil *Nodes, which is a list without nodes.
type Nodes struct {
	items []*Node
}

// Len is the number of nodes (inner nodes not counted).
func (ns *Nodes) Len() int {
	if ns == nil {
		return 0
	}
	return len(ns.items)
}

// At gives the node at the given position; nil if there is none.
func (ns *Nodes) At(index int) *Node {
	if ns == nil || index < 0 || index >= len(ns.items) {
		return nil
	}
	return ns.items[index]
}

// All gives the nodes in order, for a range loop.
func (ns *Nodes) All() iter.Seq[*Node] {
	return func(yield func(*Node) bool) {
		if ns == nil {
			return
		}
		for _, node := range ns.items {
			if !yield(node) {
				return
			}
		}
	}
}

// Slice gives the nodes as a slice: a copy, to do with as one likes.
func (ns *Nodes) Slice() []*Node {
	if ns == nil {
		return nil
	}
	return append([]*Node(nil), ns.items...)
}

// Search gives the nodes with a tag (class and number); also among the inner nodes if recursive.
func (ns *Nodes) Search(tag Tag, recursive bool) *Nodes {
	return ns.filter(recursive, func(n *Node) bool { return n.Tag() == tag })
}

// SearchNumber gives the nodes with a tag number, whatever their class; also among the inner
// nodes if recursive.
func (ns *Nodes) SearchNumber(tagNumber int, recursive bool) *Nodes {
	return ns.filter(recursive, func(n *Node) bool { return int(n.tagNumber) == tagNumber })
}

// SearchIdentifier gives the nodes with the given identifier octets; also among the inner nodes
// if recursive.
func (ns *Nodes) SearchIdentifier(identifierOctets []byte, recursive bool) *Nodes {
	return ns.filter(recursive, func(n *Node) bool {
		return n.err == nil && bytes.Equal(n.IdentifierOctets(), identifierOctets)
	})
}

// First gives the first node with the given tag, or nil; also among the inner nodes if recursive.
func (ns *Nodes) First(tag Tag, recursive bool) *Node {
	for node := range ns.scope(recursive) {
		if node.Tag() == tag {
			return node
		}
	}
	return nil
}

// Descendants gives all the nodes and their inner nodes, depth-first in the order of the data.
func (ns *Nodes) Descendants() iter.Seq[*Node] {
	return func(yield func(*Node) bool) {
		_ = ns.walk(false, func(node *Node) (bool, error) { return yield(node), nil })
	}
}

// SearchPath gives the node on a path of indexes: SearchPath(4, 0, 0) is
// At(4).Nodes().At(0).Nodes().At(0). Nil if the path is empty or an index doesn't exist.
func (ns *Nodes) SearchPath(path ...int) *Node {
	var node *Node
	current := ns
	for _, index := range path {
		node = current.At(index)
		if node == nil {
			return nil
		}
		current = node.Nodes()
	}
	return node
}

// ReadAll reads the inner nodes that decoding with Lazy left to be read, at every depth. It gives
// the error of the first ones that are not valid: the one decoding the data without the option
// gives.
func (ns *Nodes) ReadAll() error {
	return ns.walk(true, func(*Node) (bool, error) { return true, nil })
}

// Encode encodes the nodes one after the other with the given rules.
func (ns *Nodes) Encode(rules EncodingRules) ([]byte, error) {
	if ns == nil {
		return []byte{}, nil
	}
	return Encode(rules, ns.items...)
}

func (ns *Nodes) filter(recursive bool, wanted func(*Node) bool) *Nodes {
	found := &Nodes{}
	for node := range ns.scope(recursive) {
		if wanted(node) {
			found.items = append(found.items, node)
		}
	}
	return found
}

func (ns *Nodes) scope(recursive bool) iter.Seq[*Node] {
	if recursive {
		return ns.Descendants()
	}
	return ns.All()
}

// walk visits all the nodes and their inner nodes, depth-first in the order of the data, until
// visit says to stop. With strict, inner nodes that can't be read stop it with their error;
// otherwise they are passed over.
func (ns *Nodes) walk(strict bool, visit func(*Node) (bool, error)) error {
	if ns == nil {
		return nil
	}
	// An explicit stack: no recursion, whatever the depth.
	type level struct {
		items []*Node
		next  int
	}
	stack := []level{{items: ns.items}}
	for len(stack) > 0 {
		current := &stack[len(stack)-1]
		if current.next >= len(current.items) {
			stack = stack[:len(stack)-1]
			continue
		}
		node := current.items[current.next]
		current.next++
		if node == nil {
			continue
		}
		more, err := visit(node)
		if err != nil || !more {
			return err
		}
		inner, err := node.ReadNodes()
		if err != nil {
			if strict {
				return err
			}
			continue
		}
		if inner.Len() > 0 {
			stack = append(stack, level{items: inner.items})
		}
	}
	return nil
}
