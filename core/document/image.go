package document

import (
	"regexp"
	"slices"
)

// TypeImage is a top-level, asset-backed image in a version 3 document.
const TypeImage = "image"

var imageAssetIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// AssetID returns the referenced asset ID on an image node, or "" otherwise.
func (n *Node) AssetID() string {
	if n == nil || n.Type != TypeImage {
		return ""
	}
	id, _ := n.Attrs["assetId"].(string)
	return id
}

func validateImage(n *Node) error {
	if n.ID() == "" || !imageAssetIDPattern.MatchString(n.AssetID()) || hasInlineFields(n) || len(n.Content) != 0 {
		return errf(CodeInvalidSchema, "image requires a stable id and a valid assetId and cannot contain text, marks, or child nodes")
	}
	if alt, exists := n.Attrs["alt"]; exists {
		if _, ok := alt.(string); !ok {
			return errf(CodeInvalidSchema, "image alt must be a string")
		}
	}
	for key := range n.Attrs {
		if !allowedNodeAttribute(TypeImage, key) {
			return errf(CodeInvalidSchema, "attribute %q is unsupported on image", key)
		}
	}
	return nil
}

func insertImage(e *Envelope, cmd Command) error {
	if cmd.NewID == "" || !imageAssetIDPattern.MatchString(cmd.AssetID) {
		return errf(CodeInvalidCommand, "insertImage requires newId and a valid assetId")
	}
	insertAt := len(e.Content.Content)
	if cmd.Target.NodeID != "" {
		idx := e.topLevelIDIndex(cmd.Target.NodeID)
		if idx < 0 {
			return errf(CodeNodeNotFound, "no addressable top-level node with id %q", cmd.Target.NodeID)
		}
		insertAt = idx + 1
	}
	if !walkAddressableNodes(e.Content, func(n *Node) bool { return n.ID() != cmd.NewID }) {
		return errf(CodeInvalidCommand, "newId %q already exists", cmd.NewID)
	}
	image := &Node{Type: TypeImage, Attrs: map[string]any{"id": cmd.NewID, "assetId": cmd.AssetID}}
	if cmd.Alt != "" {
		image.Attrs["alt"] = cmd.Alt
	}
	e.Content.Content = slices.Insert(e.Content.Content, insertAt, image)
	e.SchemaVersion = max(e.SchemaVersion, ImageSchemaVersion)
	return nil
}

func removeImage(e *Envelope, cmd Command) error {
	idx := e.topLevelIDIndex(cmd.Target.NodeID)
	if idx < 0 || e.Content.Content[idx].Type != TypeImage {
		return errf(CodeNodeNotFound, "no image with id %q", cmd.Target.NodeID)
	}
	e.Content.Content = slices.Delete(e.Content.Content, idx, idx+1)
	return nil
}
