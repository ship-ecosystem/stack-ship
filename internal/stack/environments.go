package stack

import (
	"bytes"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"strings"
)

const ProductionEnv = ".env.production"
const exampleStart = "# BEGIN SHIP STACK"
const exampleEnd = "# END SHIP STACK"
const connectionStart = "# BEGIN SHIP STACK CONNECTIONS"
const connectionEnd = "# END SHIP STACK CONNECTIONS"

type EnvChange struct {
	Key, Value, Status string
}

type EnvReport struct {
	File    string
	Changes []EnvChange
}

type envUpdate struct {
	file          string
	data          []byte
	before, after map[string]string
}

func (p *Project) prepareEnvironments(previous *Config) ([]envUpdate, error) {
	names := []string{EnvFile, EnvFile + ".example", ProductionEnv, ProductionEnv + ".example"}
	files := map[string]envUpdate{}
	var previousPlan *Plan
	if previous != nil {
		previousPlan, _ = Build(*previous)
	}
	oldSettings := map[string]Setting{}
	if previousPlan != nil {
		for key, setting := range previousPlan.Settings {
			oldSettings[key] = setting
		}
	}
	for _, name := range names {
		data, err := optionalFile(filepath.Join(p.Dir, name))
		if err != nil {
			return nil, err
		}
		values, err := parseEnv(data)
		if err != nil {
			return nil, fmt.Errorf("%s: invalid settings", name)
		}
		if !strings.HasSuffix(name, ".example") {
			for _, key := range sortedKeys(p.Plan.Settings) {
				for _, prefix := range []string{"STACK_", "CONNECT_"} {
					if values[prefix+key] != "" && values[key] == "" {
						return nil, fmt.Errorf("%s: rename %s to %s before running setup", name, prefix+key, key)
					}
				}
			}
		}
		if strings.HasSuffix(name, ".example") {
			values = visibleExample(data)
			data = stripExample(data, oldSettings)
		}
		data = stripBlock(data, connectionStart, connectionEnd)
		files[name] = envUpdate{file: name, data: data, before: values}
	}
	dev, prod := files[EnvFile], files[ProductionEnv]
	devValues, err := parseEnv(dev.data)
	if err != nil {
		return nil, err
	}
	prodValues, err := parseEnv(prod.data)
	if err != nil {
		return nil, err
	}
	if len(dev.data) == 0 {
		dev.data = []byte("# Shared services for this Docker stack.\n")
	}
	if len(prod.data) == 0 {
		prod.data = []byte("# Settings bundled by ship-stack release.\n")
	}
	editable := p.Plan.editableConnectionSettings()
	for _, key := range sortedKeys(p.Plan.Settings) {
		setting := p.Plan.Settings[key]
		value, inDev := devValues[key]
		oldProduction, inProduction := prodValues[key]
		if setting.Secret {
			if value == "" {
				fresh, err := setting.generate()
				if err != nil {
					return nil, err
				}
				dev.data = putSetting(dev.data, key, fresh)
				value = fresh
			}
			if oldProduction == "" {
				prod.data = putSetting(prod.data, key, value)
				oldProduction = value
			}
			if err := setting.validate(key, value); err != nil {
				return nil, fmt.Errorf("%s: %w", EnvFile, err)
			}
			if err := setting.validate(key, oldProduction); err != nil {
				return nil, fmt.Errorf("%s: %w", ProductionEnv, err)
			}
			continue
		}

		productionDefault := p.productionPlan.Settings[key].Default
		if editable[key] && !inDev {
			value = setting.Default
			dev.data = putSetting(dev.data, key, value)
		}
		if !inProduction {
			switch {
			case setting.Default == productionDefault && (editable[key] || value != ""):
				prod.data = putSetting(prod.data, key, value)
			case editable[key]:
				prod.data = putSetting(prod.data, key, productionDefault)
			}
		}
	}
	for _, file := range []envUpdate{dev, prod} {
		values, err := parseEnv(file.data)
		if err != nil {
			return nil, err
		}
		environment := Development
		if file.file == ProductionEnv {
			environment = Production
		}
		requested := maps.Clone(values)
		maps.Copy(requested, p.HostPorts[environment])
		resolved, err := p.Config.ResolveHostPorts(environment, requested, false)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file.file, err)
		}
		plan := p.environmentPlan(file.file)
		for _, port := range plan.PublishedPorts {
			key := port.Variable()
			if value := resolved[key]; values[key] != value {
				file.data = putSetting(file.data, key, value)
				values[key] = value
			}
		}
		file.data, err = p.addConnections(plan, file.data, values, false)
		if err != nil {
			return nil, err
		}
		file.after, err = parseEnv(file.data)
		if err != nil {
			return nil, err
		}
		files[file.file] = file
	}
	for _, name := range []string{EnvFile + ".example", ProductionEnv + ".example"} {
		file := files[name]
		custom, err := parseEnv(file.data)
		if err != nil {
			return nil, err
		}
		file.data = appendLine(file.data, exampleStart)
		placeholders := map[string]string{}
		plan := p.environmentPlan(name)
		for _, key := range sortedKeys(plan.Settings) {
			setting := plan.Settings[key]
			if setting.Secret {
				placeholders[key] = "placeholder"
			}
			if _, present := custom[key]; present {
				continue
			}
			if setting.Secret {
				file.data = appendLine(file.data, key+"=")
			} else if editable[key] {
				file.data = append(file.data, Dotenv(map[string]string{key: setting.Default})...)
			} else if setting.derived {
				continue
			} else {
				file.data = appendLine(file.data, "# "+key+"="+setting.Default)
			}
		}
		for _, port := range plan.PublishedPorts {
			key := port.Variable()
			if _, present := custom[key]; !present {
				file.data = appendLine(file.data, fmt.Sprintf("# %s=%d", key, port.DefaultHost))
			}
		}
		file.data = appendLine(file.data, exampleEnd)
		file.data, err = p.addConnections(plan, file.data, placeholders, true)
		if err != nil {
			return nil, err
		}
		file.after = visibleExample(file.data)
		files[name] = file
	}
	updates := make([]envUpdate, 0, len(names))
	for _, name := range names {
		updates = append(updates, files[name])
	}
	return updates, nil
}

var environmentAssignment = regexp.MustCompile(`^[ \t]*(?:export[ \t]+)?([A-Za-z_][A-Za-z0-9_.]*)[ \t]*[=:]`)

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

var environmentNote = regexp.MustCompile(`[ \t]+#[^\r\n]*\r?\n?$`)

func putSetting(data []byte, key, value string) []byte {
	line := strings.TrimSuffix(string(Dotenv(map[string]string{key: value})), "\n")
	if !bytes.Contains(data, []byte(key)) {
		return appendLine(data, line)
	}
	var output bytes.Buffer
	replaced := false
	for rest := data; len(rest) > 0; {
		statement, match := environmentStatement(rest)
		rest = rest[len(statement):]
		if match == nil || string(statement[match[2]:match[3]]) != key {
			output.Write(statement)
			continue
		}
		if !replaced {
			output.Write(statement[:match[2]])
			output.WriteString(line)
			note := environmentNote.Find(statement[match[1]:])
			output.Write(bytes.TrimRight(note, "\r\n"))
			output.WriteByte('\n')
			replaced = true
		}
	}
	if replaced {
		return output.Bytes()
	}
	return appendLine(data, line)
}

func (p *Project) environmentPlan(file string) *Plan {
	if file == ProductionEnv || file == ProductionEnv+".example" {
		return p.productionPlan
	}
	return p.Plan
}

func (p *Project) addConnections(plan *Plan, data []byte, values map[string]string, example bool) ([]byte, error) {
	existing, err := parseEnv(data)
	if err != nil {
		return nil, err
	}
	var derived []byte
	for _, name := range ServiceNames(p.Config) {
		connection, err := plan.ConnectionEnv(name, values)
		if err != nil {
			return nil, err
		}
		output := map[string]string{}
		for key, value := range connection {
			setting := envPrefix(name) + key
			if _, exists := existing[setting]; exists {
				continue
			}
			if example {
				expression := plan.Connections[name][key]
				for _, match := range settingRef.FindAllStringSubmatch(expression, -1) {
					if plan.Settings[match[1]].Secret {
						value = ""
						break
					}
				}
			}
			output[setting] = value
		}
		if len(output) > 0 {
			derived = appendLine(derived, "# "+name)
			derived = append(derived, Dotenv(output)...)
		}
	}
	if len(derived) == 0 {
		return data, nil
	}
	data = appendLine(data, connectionStart)
	data = appendLine(data, "# Generated connection values. Copy them to the app using its connection variable names.")
	return appendLine(append(data, derived...), connectionEnd), nil
}

func (p *Plan) editableConnectionSettings() map[string]bool {
	editable := map[string]bool{}
	for service, fields := range p.Connections {
		for field := range fields {
			key := envPrefix(service) + field
			if setting, exists := p.Settings[key]; exists && !setting.derived {
				editable[key] = true
			}
		}
	}
	return editable
}

func stripBlock(data []byte, startLine, endLine string) []byte {
	marker := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(startLine) + `\r?\n`)
	start := marker.FindIndex(data)
	if start != nil {
		marker = regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(endLine) + `\r?(?:\n|$)`)
		if end := marker.FindIndex(data[start[1]:]); end != nil {
			return append(append([]byte{}, data[:start[0]]...), data[start[1]+end[1]:]...)
		}
	}
	return data
}

func stripExample(data []byte, old map[string]Setting) []byte {
	data = stripBlock(data, exampleStart, exampleEnd)
	header := "# Ship Stack settings. Keep credentials in .env.\n"
	if !bytes.HasPrefix(data, []byte(header)) {
		return data
	}
	var keep []byte
	for line := range strings.SplitSeq(strings.TrimSuffix(string(data[len(header):]), "\n"), "\n") {
		if line == "" {
			continue
		}
		key, value, _ := strings.Cut(strings.TrimPrefix(line, "# "), "=")
		if setting, found := old[key]; found && ((line == key+"=" && setting.Secret) || (line == "# "+key+"="+value && setting.Default == value)) {
			continue
		}
		keep = appendLine(keep, line)
	}
	return keep
}

var exampleDefault = regexp.MustCompile(`(?m)^# ([A-Z0-9_]+)=(.*)$`)

func visibleExample(data []byte) map[string]string {
	values, _ := parseEnv(data)
	if values == nil {
		values = map[string]string{}
	}
	start, end, found := strings.Cut(string(data), exampleStart+"\n")
	if found {
		end, _, _ = strings.Cut(end, exampleEnd)
	} else if strings.HasPrefix(start, "# Ship Stack settings. Keep credentials in .env.\n") {
		end = start
	}
	for _, match := range exampleDefault.FindAllStringSubmatch(end, -1) {
		if _, exists := values[match[1]]; !exists {
			values[match[1]] = match[2]
		}
	}
	return values
}

func (e envUpdate) report() EnvReport {
	report := EnvReport{File: e.file}
	keys := map[string]bool{}
	for key := range e.before {
		keys[key] = true
	}
	for key := range e.after {
		keys[key] = true
	}
	for _, key := range sortedKeys(keys) {
		before, existed := e.before[key]
		after, present := e.after[key]
		status := "Kept"
		switch {
		case !present:
			after, status = before, "Removed"
		case !existed:
			status = "Added"
		case before != after:
			status = "Updated"
		}
		report.Changes = append(report.Changes, EnvChange{key, after, status})
	}
	return report
}
