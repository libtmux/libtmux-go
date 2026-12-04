package cli

import (
	"encoding/json"
	"errors"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

var jsonNumberPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

var yamlDecimalPattern = regexp.MustCompile(`^([+-]?)([0-9]*)(\.[0-9]*)?([eE][+-]?[0-9]+)?$`)

// yamlNumber converts a YAML numeric spelling to a JSON number without
// rounding its digits or expanding its exponent.
func yamlNumber(text string, resolvedNumber bool) (json.Number, bool) {
	if text == "" || !strings.ContainsRune("0123456789+-.", rune(text[0])) {
		return "", false
	}
	if jsonNumberPattern.MatchString(text) {
		return json.Number(text), true
	}
	plain := strings.ReplaceAll(text, "_", "")
	integerText := text
	if resolvedNumber {
		integerText = plain
	}
	// Base zero recognizes 0x, 0o, 0b and the legacy octal form used by go-yaml.
	if integer, ok := new(big.Int).SetString(integerText, 0); ok {
		return json.Number(integer.String()), true
	}
	if !resolvedNumber && text != plain {
		// Check separator placement before stripping it from an unresolved scalar.
		if _, err := strconv.ParseFloat(text, 64); err != nil && !errors.Is(err, strconv.ErrRange) {
			return "", false
		}
	}
	parts := yamlDecimalPattern.FindStringSubmatch(plain)
	if parts == nil || parts[2] == "" && len(parts[3]) < 2 {
		return "", false
	}
	integer := strings.TrimLeft(parts[2], "0")
	if integer == "" {
		integer = "0"
	}
	fraction := parts[3]
	if fraction == "." {
		fraction = ".0"
	}
	return json.Number(strings.TrimPrefix(parts[1], "+") + integer + fraction + parts[4]), true
}

// restoreYAMLNumbers runs after yaml.Node.Decode has validated the mapping and
// bounded alias expansion. Decoding the keys through yaml also honors merges.
func restoreYAMLNumbers(node *yaml.Node, value any) (any, error) {
	for node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	switch node.Kind {
	case yaml.ScalarNode:
		tag := node.ShortTag()
		resolvedNumber := tag == "!!int" || tag == "!!float"
		// go-yaml classifies some out-of-range plain numbers as strings.
		if resolvedNumber || tag == "!!str" && node.Style == 0 {
			if n, ok := yamlNumber(node.Value, resolvedNumber); ok {
				return n, nil
			}
		}
	case yaml.MappingNode:
		if values := mapping(value); values != nil {
			var fields map[string]yaml.Node
			if err := node.Decode(&fields); err != nil {
				return nil, err
			}
			for name, child := range fields {
				item, err := restoreYAMLNumbers(&child, values[name])
				if err != nil {
					return nil, err
				}
				values[name] = item
			}
		}
	case yaml.SequenceNode:
		values := array(value)
		for index, value := range values {
			item, err := restoreYAMLNumbers(node.Content[index], value)
			if err != nil {
				return nil, err
			}
			values[index] = item
		}
	case yaml.DocumentNode, yaml.AliasNode:
	}
	return value, nil
}

type yamlScalar struct {
	value string
	style yaml.Style
}

// MarshalYAML emits the scalar without applying Go's numeric types.
func (s yamlScalar) MarshalYAML() (any, error) {
	return &yaml.Node{Kind: yaml.ScalarNode, Value: s.value, Style: s.style}, nil
}

func marshalDocumentYAML(value any) ([]byte, error) {
	return yaml.Marshal(yamlNumberValues(value))
}

func yamlNumberValues(value any) any {
	switch v := value.(type) {
	case json.Number:
		return yamlScalar{value: v.String()}
	case string:
		if _, numeric := yamlNumber(v, false); numeric {
			return yamlScalar{value: v, style: yaml.DoubleQuotedStyle}
		}
		return v
	case document:
		out := make(document, len(v))
		for key, item := range v {
			out[key] = yamlNumberValues(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for index, item := range v {
			out[index] = yamlNumberValues(item)
		}
		return out
	default:
		return value
	}
}

// numberText supplies tmux's string operands. Keep a compact spelling such as
// "4" for 4.0 only when it denotes exactly the value in the document.
func numberText(number json.Number) string {
	text := number.String()
	if !strings.ContainsAny(text, ".eE") {
		return text
	}
	f, err := number.Float64()
	if err != nil {
		return text
	}
	short := strconv.FormatFloat(f, 'g', -1, 64)
	if text == short || f == 0 && !numberIsZero(number) {
		return text
	}
	if f == 0 {
		return short
	}
	exact, ok := new(big.Rat).SetString(text)
	display, _ := new(big.Rat).SetString(short)
	if ok && exact.Cmp(display) == 0 {
		return short
	}
	return text
}

func numberIsZero(number json.Number) bool {
	mantissa, _, _ := strings.Cut(strings.ToLower(number.String()), "e")
	return !strings.ContainsAny(mantissa, "123456789")
}
