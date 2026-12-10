package stack

import (
	"bytes"
	"fmt"
	"regexp"
)

func legacyEnvironmentNames(plans ...*Plan) map[string]string {
	names := map[string]string{}
	for _, plan := range plans {
		if plan == nil {
			continue
		}
		for key := range plan.Settings {
			names["STACK_"+key] = key
		}
		for name, fields := range plan.Connections {
			for field := range fields {
				key := envPrefix(name) + field
				names["CONNECT_"+key] = key
			}
		}
	}
	return names
}

var environmentAssignment = regexp.MustCompile(`^[ \t]*(?:export[ \t]+)?([A-Za-z_][A-Za-z0-9_.]*)[ \t]*[=:]`)
var environmentReference = regexp.MustCompile(`(?:\\|\$)?\$\{?([A-Za-z_][A-Za-z0-9_]*)`)

func migrateEnvironmentNames(data []byte, names map[string]string) ([]byte, error) {
	values, err := parseEnv(data)
	if err != nil {
		return nil, err
	}
	owners := map[string]string{}
	active := map[string]string{}
	for _, old := range sortedKeys(names) {
		value, exists := values[old]
		if !exists {
			continue
		}
		key := names[old]
		active[old] = key
		current := owners[key]
		if current == "" {
			if _, exists := values[key]; !exists {
				owners[key] = old
				continue
			}
			current = key
			owners[key] = key
		}
		if values[current] != value {
			return nil, fmt.Errorf("%s and %s both set %s with different values; keep the intended value under %s", current, old, key, key)
		}
	}
	if len(active) == 0 {
		return data, nil
	}

	var migrated bytes.Buffer
	for len(data) > 0 {
		line, match := environmentStatement(data)
		data = data[len(line):]
		if match == nil {
			migrated.Write(line)
			continue
		}
		old := string(line[match[2]:match[3]])
		key := old
		if renamed, exists := active[old]; exists {
			if owners[renamed] != old {
				continue
			}
			key = renamed
		}
		migrated.Write(line[:match[2]])
		migrated.WriteString(key)
		value := line[match[1]:]
		migrated.Write(line[match[3]:match[1]])
		if bytes.HasPrefix(bytes.TrimSpace(value), []byte("'")) {
			migrated.Write(value)
		} else {
			migrated.Write(environmentReference.ReplaceAllFunc(value, func(reference []byte) []byte {
				if reference[0] != '$' || reference[1] == '$' {
					return reference
				}
				part := environmentReference.FindSubmatchIndex(reference)
				if key, exists := active[string(reference[part[2]:part[3]])]; exists {
					return append(append([]byte{}, reference[:part[2]]...), key...)
				}
				return reference
			}))
		}
	}
	return migrated.Bytes(), nil
}

func environmentStatement(data []byte) ([]byte, []int) {
	end := environmentLineEnd(data)
	match := environmentAssignment.FindSubmatchIndex(data[:end])
	if match != nil {
		// Use the dotenv parser to keep quoted multiline assignments intact.
		for end < len(data) {
			if _, err := parseEnv(data[:end]); err == nil {
				break
			}
			end += environmentLineEnd(data[end:])
		}
	}
	return data[:end], match
}

func environmentLineEnd(data []byte) int {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1
	}
	return len(data)
}
