package cql

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const historicalInteropPython = "/home/marcus/Developer/engagerise/engageriseapp/.venv/bin/python"
const historicalEngageRiseAppRoot = "/home/marcus/Developer/engagerise/engageriseapp/.worktrees/fiscald-deploy"

type interopFixture struct {
	pythonBin    string
	appRoot      string
	cqlCodecPath string
}

func existingFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func existingDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// requireInteropFixture resolve a dependencia ambiental real dos testes de
// interop sem acoplar CI a uma maquina especifica. O fallback historico
// preserva o fluxo dev original; fora dele o teste declara skip honesto.
func requireInteropFixture(t *testing.T) interopFixture {
	t.Helper()

	pythonBin := os.Getenv("OPENCLQL_INTEROP_PYTHON")
	if pythonBin == "" && existingFile(historicalInteropPython) {
		pythonBin = historicalInteropPython
	}
	if pythonBin == "" || !existingFile(pythonBin) {
		if pythonBin != "" {
			t.Skipf("interop fixture not provisioned: OPENCLQL_INTEROP_PYTHON=%q does not exist", pythonBin)
		}
		t.Skip("interop fixture not provisioned: set OPENCLQL_INTEROP_PYTHON")
	}

	appRoot := os.Getenv("ENGAGERISEAPP_ROOT")
	if appRoot == "" && existingDir(historicalEngageRiseAppRoot) {
		appRoot = historicalEngageRiseAppRoot
	}
	if appRoot == "" || !existingDir(appRoot) {
		if appRoot != "" {
			t.Skipf("interop fixture not provisioned: ENGAGERISEAPP_ROOT=%q does not exist", appRoot)
		}
		t.Skip("interop fixture not provisioned: set ENGAGERISEAPP_ROOT")
	}

	fixture := interopFixture{
		pythonBin:    pythonBin,
		appRoot:      appRoot,
		cqlCodecPath: filepath.Join(appRoot, "backend", "db", "cql_codec.py"),
	}
	if !existingFile(fixture.cqlCodecPath) {
		t.Skipf("interop fixture not provisioned: %s not found; set ENGAGERISEAPP_ROOT", fixture.cqlCodecPath)
	}
	return fixture
}

func pythonPathWithAppRoot(appRoot string) string {
	if current := os.Getenv("PYTHONPATH"); current != "" {
		return fmt.Sprintf("%s%c%s", appRoot, os.PathListSeparator, current)
	}
	return appRoot
}

// runPython executa probes Python com o interpreter resolvido e expoe a raiz
// do app via PYTHONPATH, substituindo os sys.path absolutos antigos.
func runPython(t *testing.T, script string) string {
	t.Helper()
	fixture := requireInteropFixture(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "interop_probe.py")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatalf("escrever script: %v", err)
	}
	cmd := exec.Command(fixture.pythonBin, path)
	cmd.Env = append(os.Environ(), "PYTHONPATH="+pythonPathWithAppRoot(fixture.appRoot))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python falhou: %v\n%s", err, out)
	}
	return string(out)
}
