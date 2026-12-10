package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvironmentUpgradeUsesOneKeyPerServiceSetting(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Services["silo"] = "silo"
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		EnvFile: "# Keep this comment\n" +
			"export STACK_SILO_AWS_ACCESS_KEY_ID='existing-access' # Keep this note\n" +
			"STACK_SILO_AWS_SECRET_ACCESS_KEY='existing-secret'\n" +
			"STACK_SILO_AWS_BUCKET=local-bucket\n" +
			"APP_BUCKET=${STACK_SILO_AWS_BUCKET}\n" +
			connectionStart + "\nCONNECT_SILO_AWS_BUCKET=local-bucket\n" + connectionEnd + "\n",
		ProductionEnv: "STACK_SILO_AWS_ACCESS_KEY_ID='' # Seed from development\n" +
			"STACK_SILO_AWS_SECRET_ACCESS_KEY=production-secret\nSTACK_SILO_AWS_BUCKET=production-bucket\n",
		EnvFile + ".example": exampleStart + "\nSTACK_SILO_AWS_ACCESS_KEY_ID=\n" + exampleEnd + "\n" +
			connectionStart + "\nCONNECT_SILO_AWS_BUCKET=old-example\n" + connectionEnd + "\n",
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := project.Save(nil); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{EnvFile, ProductionEnv, EnvFile + ".example", ProductionEnv + ".example"} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "STACK_SILO_") || strings.Contains(string(data), "CONNECT_SILO_") {
			t.Errorf("%s retained a legacy key", file)
		}
		for _, key := range []string{"SILO_AWS_BUCKET", "SILO_AWS_ACCESS_KEY_ID", "SILO_AWS_SECRET_ACCESS_KEY", "SILO_AWS_ENDPOINT"} {
			if strings.Count(string(data), key+"=") != 1 {
				t.Errorf("%s must contain one assignment for %s", file, key)
			}
		}
		values, err := parseEnv(data)
		if err != nil {
			t.Fatal(err)
		}
		switch file {
		case EnvFile:
			if values["SILO_AWS_BUCKET"] != "local-bucket" || values["APP_BUCKET"] != "local-bucket" ||
				values["SILO_AWS_ACCESS_KEY_ID"] != "existing-access" || values["SILO_AWS_SECRET_ACCESS_KEY"] != "existing-secret" ||
				!strings.HasPrefix(string(data), "# Keep this comment\nexport SILO_AWS_ACCESS_KEY_ID='existing-access' # Keep this note\n") {
				t.Error("development migration changed saved credentials, settings, or comments")
			}
		case ProductionEnv:
			if values["SILO_AWS_BUCKET"] != "production-bucket" || values["SILO_AWS_SECRET_ACCESS_KEY"] != "production-secret" ||
				values["SILO_AWS_ACCESS_KEY_ID"] != "existing-access" {
				t.Error("production migration changed settings or failed to seed a missing credential")
			}
		default:
			if values["SILO_AWS_BUCKET"] != "local" || values["SILO_AWS_ACCESS_KEY_ID"] != "" || values["SILO_AWS_SECRET_ACCESS_KEY"] != "" {
				t.Errorf("%s should show the bucket default and blank credentials", file)
			}
		}
	}
}

func TestEnvironmentMigrationPreservesMultilineValuesAndDetectsConflicts(t *testing.T) {
	names := map[string]string{"STACK_SILO_AWS_BUCKET": "SILO_AWS_BUCKET", "STACK_SILO_AWS_SECRET_ACCESS_KEY": "SILO_AWS_SECRET_ACCESS_KEY"}
	input := "STACK_SILO_AWS_SECRET_ACCESS_KEY='first line\nSTACK_SILO_AWS_BUCKET=part of the value'\nSTACK_SILO_AWS_BUCKET=bucket\n"
	want := "SILO_AWS_SECRET_ACCESS_KEY='first line\nSTACK_SILO_AWS_BUCKET=part of the value'\nSILO_AWS_BUCKET=bucket\n"
	data, err := migrateEnvironmentNames([]byte(input), names)
	if err != nil || string(data) != want {
		t.Fatalf("multiline migration changed quoted content: %v", err)
	}
	_, err = migrateEnvironmentNames([]byte("STACK_SILO_AWS_BUCKET=first\nSILO_AWS_BUCKET=second\n"), names)
	if err == nil || !strings.Contains(err.Error(), "different values") {
		t.Fatalf("expected a conflict when both names are set: %v", err)
	}
}
