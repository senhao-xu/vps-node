package subscription

import (
	"bytes"
	"errors"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

var subscriptionProxyFields = []string{
	"name", "type", "server", "port",
	"uuid", "cipher", "alterId", "password", "psk", "username",
	"udp",
	"network", "flow", "encryption",
	"tls", "sni", "servername", "skip-cert-verify", "client-fingerprint", "reality-opts",
	"obfs", "obfs-password", "ports",
}

func marshalClash(config map[string]any, proxies []map[string]any) ([]byte, error) {
	config["proxies"] = nil
	var root yaml.Node
	if err := root.Encode(config); err != nil {
		return nil, err
	}
	seq, err := proxiesFlowSequence(proxies)
	if err != nil {
		return nil, err
	}
	replaced := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "proxies" {
			root.Content[i+1] = seq
			replaced = true
			break
		}
	}
	if !replaced {
		return nil, errors.New("rendered Clash document has no proxies key")
	}
	masks := maskAstralRunes(&root)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&root); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	doc := spaceFlowItems(buf.String(), len(proxies))
	for original, placeholder := range masks {
		doc = strings.ReplaceAll(doc, string(placeholder), string(original))
	}
	return []byte(doc), nil
}

func proxiesFlowSequence(proxies []map[string]any) (*yaml.Node, error) {
	seq := &yaml.Node{Kind: yaml.SequenceNode}
	for _, proxy := range proxies {
		item, err := orderedProxyMapping(proxy, subscriptionProxyFields)
		if err != nil {
			return nil, err
		}
		if err := quoteTypeLikeKeys(item); err != nil {
			return nil, err
		}
		seq.Content = append(seq.Content, item)
	}
	return seq, nil
}

// orderedYAMLMapping leaves its key nodes untagged, so a key such as "123" or
// "true" would be written plain and read back as a number or bool where the
// block-style output quoted it. Re-encoding hands that decision to yaml.v3;
// RenderProxiesFragment keeps the bare nodes because its text is pinned.
func quoteTypeLikeKeys(n *yaml.Node) error {
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			if key := n.Content[i]; key.Tag == "" {
				if err := key.Encode(key.Value); err != nil {
					return err
				}
			}
			if err := quoteTypeLikeKeys(n.Content[i+1]); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for _, child := range n.Content {
			if err := quoteTypeLikeKeys(child); err != nil {
				return err
			}
		}
	}
	return nil
}

// yaml.v3 treats every rune from U+10000 up (emoji included) as non-printable
// and escapes it as "\U0001F1ED", so astral runes are swapped for unused
// private-use runes that the emitter writes as-is. Node.Encode recorded the
// double-quoted style it saw the escaped value in, hence the Style reset.
func maskAstralRunes(root *yaml.Node) map[rune]rune {
	used := map[rune]bool{}
	eachScalar(root, func(n *yaml.Node) {
		for _, r := range n.Value {
			used[r] = true
		}
	})

	masks := map[rune]rune{}
	next := rune(0xF8FF)
	eachScalar(root, func(n *yaml.Node) {
		if n.Kind != yaml.ScalarNode || !utf8.ValidString(n.Value) || !strings.ContainsFunc(n.Value, isAstral) {
			return
		}
		masked := false
		n.Value = strings.Map(func(r rune) rune {
			if !isAstral(r) {
				return r
			}
			if placeholder, ok := masks[r]; ok {
				masked = true
				return placeholder
			}
			for next >= 0xE000 && used[next] {
				next--
			}
			if next < 0xE000 {
				return r
			}
			placeholder := next
			next--
			masks[r], used[placeholder] = placeholder, true
			masked = true
			return placeholder
		}, n.Value)
		if masked {
			n.Style = 0
		}
	})
	return masks
}

func eachScalar(n *yaml.Node, fn func(*yaml.Node)) {
	switch n.Kind {
	case yaml.MappingNode, yaml.SequenceNode:
		for _, child := range n.Content {
			eachScalar(child, fn)
		}
	default:
		fn(n)
	}
}

func isAstral(r rune) bool {
	return r >= 0x10000
}

func spaceFlowItems(doc string, count int) string {
	if count == 0 {
		return doc
	}
	lines := strings.SplitAfter(doc, "\n")
	start := -1
	for i, line := range lines {
		if line == "proxies:\n" {
			if start >= 0 {
				return doc
			}
			start = i + 1
		}
	}
	if start < 0 {
		return doc
	}
	for i := start; i < start+count && i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(line, "  - {") && strings.HasSuffix(line, "}\n") {
			inner := strings.TrimSuffix(strings.TrimPrefix(line, "  - {"), "}\n")
			if inner != "" {
				inner = " " + inner + " "
			}
			lines[i] = "  - {" + inner + "}\n"
		}
	}
	return strings.Join(lines, "")
}
