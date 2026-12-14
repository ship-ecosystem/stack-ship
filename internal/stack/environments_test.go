package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvironmentSetupPreservesCanonicalSettings(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Services["silo"] = "silo"
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		EnvFile: "# Keep this comment\n" +
			"export SILO_AWS_ACCESS_KEY_ID='existing-access' # Keep this note\n" +
			"SILO_AWS_SECRET_ACCESS_KEY='existing-secret'\n" +
			"SILO_AWS_BUCKET=local-bucket\n" +
			"APP_BUCKET=${SILO_AWS_BUCKET}\n" +
			connectionStart + "\nSILO_AWS_BUCKET=local-bucket\n" + connectionEnd + "\n",
		ProductionEnv: "SILO_AWS_ACCESS_KEY_ID='' # Seed from development\n" +
			"SILO_AWS_SECRET_ACCESS_KEY=production-secret\nSILO_AWS_BUCKET=production-bucket\n",
		EnvFile + ".example": exampleStart + "\nSILO_AWS_ACCESS_KEY_ID=\n" + exampleEnd + "\n" +
			connectionStart + "\nSILO_AWS_BUCKET=old-example\n" + connectionEnd + "\n",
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
				t.Error("development setup changed saved credentials, settings, or comments")
			}
		case ProductionEnv:
			if values["SILO_AWS_BUCKET"] != "production-bucket" || values["SILO_AWS_SECRET_ACCESS_KEY"] != "production-secret" ||
				values["SILO_AWS_ACCESS_KEY_ID"] != "existing-access" {
				t.Error("production setup changed settings or failed to seed a missing credential")
			}
		default:
			if values["SILO_AWS_BUCKET"] != "local" || values["SILO_AWS_ACCESS_KEY_ID"] != "" || values["SILO_AWS_SECRET_ACCESS_KEY"] != "" {
				t.Errorf("%s should show the bucket default and blank credentials", file)
			}
		}
	}
}

func TestSetupRequiresMovingOldCredentialsBeforeGeneratingNewOnes(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Services["silo"] = "silo"
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	original := "STACK_SILO_AWS_ACCESS_KEY_ID=existing-access\n"
	path := filepath.Join(dir, EnvFile)
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := project.Save(nil); err == nil || !strings.Contains(err.Error(), "rename STACK_SILO_AWS_ACCESS_KEY_ID to SILO_AWS_ACCESS_KEY_ID") {
		t.Fatalf("expected a diagnostic for the old credential, got %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != original {
		t.Fatalf("setup changed the existing credentials: %v", err)
	}
}

func TestPutSettingKeepsUnrelatedMultilineValues(t *testing.T) {
	input := "OTHER='first line\nSILO_AWS_BUCKET=part of the value'\nSILO_AWS_BUCKET=old\n"
	want := "OTHER='first line\nSILO_AWS_BUCKET=part of the value'\nSILO_AWS_BUCKET=next\n"
	if actual := string(putSetting([]byte(input), "SILO_AWS_BUCKET", "next")); actual != want {
		t.Fatalf("got %q, want %q", actual, want)
	}
}
