package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

const (
	goLicensesVersion = "v1.6.0"
	fingerprintSchema = "v1"
	reportTemplate    = "{{ range . }}{{ .Name }}\t{{ .LicenseURL }}\t{{ .LicenseName }}\t{{ .LicensePath }}\n{{ end }}"
)

type ThirdPartyLicense struct {
	Name        string `json:"name"`
	LicenseName string `json:"license_name"`
	LicenseURL  string `json:"license_url"`
	LicenseText string `json:"license_text"`
}

type ProjectLicense struct {
	LicenseURL  string `json:"license_url"`
	LicenseName string `json:"license_name"`
	LicenseText string `json:"license_text"`
}

type LicensesDocument struct {
	Project    ProjectLicense      `json:"project"`
	ThirdParty []ThirdPartyLicense `json:"third_party"`
}

type reportEntry struct {
	Name        string
	LicenseURL  string
	LicenseName string
	LicensePath string
}

func main() {
	target := flag.String("target", "", "Go package/module path to analyze")
	output := flag.String("output", "", "Output JSON path")
	goos := flag.String("goos", "", "GOOS value for go-licenses (optional)")
	cgoEnabled := flag.Bool("cgo", false, "Whether to enable CGO for go-licenses (optional)")
	flag.Parse()

	if strings.TrimSpace(*target) == "" {
		fmt.Fprintln(os.Stderr, "target is required")
		os.Exit(1)
	}
	if strings.TrimSpace(*output) == "" {
		fmt.Fprintln(os.Stderr, "output is required")
		os.Exit(1)
	}

	modulePath, err := currentModulePath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed to resolve current module path:", err)
		os.Exit(1)
	}
	moduleDir, err := currentModuleDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed to resolve current module directory:", err)
		os.Exit(1)
	}

	projectLicenseTextBytes, err := os.ReadFile(filepath.Join(moduleDir, "LICENSE"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed to read project LICENSE:", err)
		os.Exit(1)
	}

	env := []string{
		fmt.Sprintf("GOOS=%s", *goos),
	}
	if *cgoEnabled {
		env = append(env, "CGO_ENABLED=1")
	}

	// Only run go list before generating when output already exists, because
	// callers may //go:embed the output file (e.g. licenses.json).
	var currentHash string
	fpPath := fingerprintPath(*output)
	if fileNonEmpty(*output) && fileNonEmpty(fpPath) {
		savedHashBytes, readErr := os.ReadFile(fpPath)
		if readErr == nil {
			hash, fpErr := computeFingerprint(env, *target, *goos, *cgoEnabled, projectLicenseTextBytes)
			if fpErr != nil {
				fmt.Fprintln(os.Stderr, "warning: failed to compute input fingerprint:", fpErr)
			} else {
				currentHash = hash
				if shouldSkipGeneration(*output, fpPath, currentHash, string(savedHashBytes)) {
					fmt.Fprintln(os.Stderr, "licenses.json is up to date, skipping go-licenses")
					return
				}
			}
		}
	}

	goLicensesBin, err := ensureGoLicenses()
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed to ensure go-licenses:", err)
		os.Exit(1)
	}

	tempRoot, err := os.MkdirTemp("", "go-licenses-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed to create temp directory:", err)
		os.Exit(1)
	}
	defer os.RemoveAll(tempRoot)

	tplPath := filepath.Join(tempRoot, "report.tmpl")
	if err := os.WriteFile(tplPath, []byte(reportTemplate), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "failed to write report template:", err)
		os.Exit(1)
	}

	reportOutput, err := runCmd(env, goLicensesBin, "report", *target, "--template", tplPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed to generate go-licenses report:", err)
		os.Exit(1)
	}

	entries, err := parseTemplateReport(reportOutput)
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed to parse go-licenses report:", err)
		os.Exit(1)
	}

	var savePath string
	ensureSaved := func() (string, error) {
		if savePath != "" {
			return savePath, nil
		}
		savePath = filepath.Join(tempRoot, "licenses")
		if _, err := runCmd(env, goLicensesBin, "save", *target, "--save_path", savePath); err != nil {
			return "", err
		}
		return savePath, nil
	}

	licenses := make([]ThirdPartyLicense, 0, len(entries))
	for _, entry := range entries {
		if entry.Name == "" || entry.LicenseURL == "" || entry.LicenseName == "" {
			continue
		}
		if entry.Name == modulePath || strings.HasPrefix(entry.Name, modulePath+"/") {
			continue
		}

		var licenseText []byte
		if entry.LicensePath != "" {
			licenseText, err = os.ReadFile(entry.LicensePath)
		}
		if entry.LicensePath == "" || err != nil {
			fallbackDir, saveErr := ensureSaved()
			if saveErr != nil {
				fmt.Fprintln(os.Stderr, "failed to collect license texts:", saveErr)
				os.Exit(1)
			}
			licensePath, findErr := findLicenseFile(fallbackDir, entry.Name)
			if findErr != nil {
				fmt.Fprintf(os.Stderr, "failed to find license file for %s: %v\n", entry.Name, findErr)
				os.Exit(1)
			}
			licenseText, err = os.ReadFile(licensePath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "failed to read license text for %s: %v\n", entry.Name, err)
				os.Exit(1)
			}
		}

		licenses = append(licenses, ThirdPartyLicense{
			Name:        entry.Name,
			LicenseName: entry.LicenseName,
			LicenseURL:  entry.LicenseURL,
			LicenseText: strings.TrimSpace(string(licenseText)),
		})
	}

	sort.Slice(licenses, func(i, j int) bool {
		return licenses[i].Name < licenses[j].Name
	})

	document := LicensesDocument{
		Project: ProjectLicense{
			LicenseURL:  "https://github.com/ikafly144/au_mod_installer/blob/master/LICENSE",
			LicenseName: "GPL-3.0",
			LicenseText: strings.TrimSpace(string(projectLicenseTextBytes)),
		},
		ThirdParty: licenses,
	}

	if err := os.MkdirAll(filepath.Dir(*output), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "failed to create output directory:", err)
		os.Exit(1)
	}

	encoded, err := json.Marshal(document, jsontext.WithIndent("  "))
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed to encode JSON:", err)
		os.Exit(1)
	}
	encoded = append(encoded, '\n')
	if err := os.WriteFile(*output, encoded, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "failed to write output file:", err)
		os.Exit(1)
	}

	if currentHash == "" {
		hash, fpErr := computeFingerprint(env, *target, *goos, *cgoEnabled, projectLicenseTextBytes)
		if fpErr != nil {
			fmt.Fprintln(os.Stderr, "warning: failed to compute input fingerprint after generation:", fpErr)
			return
		}
		currentHash = hash
	}
	if err := os.WriteFile(fpPath, []byte(currentHash+"\n"), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "warning: failed to write fingerprint file:", err)
	}
}

func fingerprintPath(output string) string {
	return output + ".sha256"
}

func fileNonEmpty(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}

func shouldSkipGeneration(outputPath, fpPath, currentHash, savedHash string) bool {
	if currentHash == "" || strings.TrimSpace(savedHash) == "" {
		return false
	}
	if !fileNonEmpty(outputPath) || !fileNonEmpty(fpPath) {
		return false
	}
	return strings.TrimSpace(savedHash) == strings.TrimSpace(currentHash)
}

func buildFingerprint(target, goos string, cgoEnabled bool, modules []string, projectLicenseBytes []byte) string {
	seen := make(map[string]struct{}, len(modules))
	unique := make([]string, 0, len(modules))
	for _, m := range modules {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if _, ok := seen[m]; ok {
			continue
		}
		seen[m] = struct{}{}
		unique = append(unique, m)
	}
	sort.Strings(unique)

	h := sha256.New()
	writeField := func(s string) {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	writeField(fingerprintSchema)
	writeField(goLicensesVersion)
	writeField(target)
	writeField(goos)
	writeField(fmt.Sprintf("%t", cgoEnabled))
	writeField(strings.Join(unique, "\n"))
	h.Write(projectLicenseBytes)
	return hex.EncodeToString(h.Sum(nil))
}

func computeFingerprint(env []string, target, goos string, cgoEnabled bool, projectLicenseBytes []byte) (string, error) {
	out, err := runCmd(
		env,
		"go",
		"list",
		"-deps",
		"-f",
		"{{with .Module}}{{.Path}}@{{.Version}}{{with .Replace}}=>{{.Path}}@{{.Version}}{{end}}{{end}}",
		target,
	)
	if err != nil {
		return "", err
	}
	return buildFingerprint(target, goos, cgoEnabled, strings.Split(out, "\n"), projectLicenseBytes), nil
}

func parseTemplateReport(content string) ([]reportEntry, error) {
	var entries []reportEntry
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 4 {
			return nil, fmt.Errorf("unexpected report line (expected 4 tab-separated fields, got %d): %q", len(fields), line)
		}
		entries = append(entries, reportEntry{
			Name:        strings.TrimSpace(fields[0]),
			LicenseURL:  strings.TrimSpace(strings.ReplaceAll(fields[1], "\\", "/")),
			LicenseName: strings.TrimSpace(fields[2]),
			LicensePath: strings.TrimSpace(fields[3]),
		})
	}
	return entries, nil
}

func runCmd(env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), env...)
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		stderrText := strings.TrimSpace(stderr.String())
		if stderrText != "" {
			return "", fmt.Errorf("%w: %s", err, stderrText)
		}
		return "", err
	}
	return stdout.String(), nil
}

func currentModulePath() (string, error) {
	output, err := runCmd(nil, "go", "list", "-m", "-f", "{{.Path}}")
	if err != nil {
		return "", err
	}
	modulePath := strings.TrimSpace(output)
	if modulePath == "" {
		return "", fmt.Errorf("empty module path")
	}
	return modulePath, nil
}

func currentModuleDir() (string, error) {
	output, err := runCmd(nil, "go", "list", "-m", "-f", "{{.Dir}}")
	if err != nil {
		return "", err
	}
	moduleDir := strings.TrimSpace(output)
	if moduleDir == "" {
		return "", fmt.Errorf("empty module directory")
	}
	return moduleDir, nil
}

func goLicensesBinName() string {
	if runtime.GOOS == "windows" {
		return "go-licenses.exe"
	}
	return "go-licenses"
}

func resolveGoLicensesBin() (string, error) {
	if bin, err := exec.LookPath("go-licenses"); err == nil {
		return bin, nil
	}
	gopathOut, err := runCmd(nil, "go", "env", "GOPATH")
	if err == nil {
		gopath := strings.TrimSpace(gopathOut)
		if gopath != "" {
			candidate := filepath.Join(gopath, "bin", goLicensesBinName())
			if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
				return candidate, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

func ensureGoLicenses() (string, error) {
	if bin, err := resolveGoLicensesBin(); err == nil {
		return bin, nil
	}

	fmt.Fprintf(os.Stderr, "go-licenses not found, installing %s...\n", goLicensesVersion)
	cmd := exec.Command("go", "install", "github.com/google/go-licenses@"+goLicensesVersion)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("failed to install go-licenses: %w", err)
	}
	fmt.Fprintln(os.Stderr, "go-licenses installed successfully")

	bin, err := resolveGoLicensesBin()
	if err != nil {
		return "", fmt.Errorf("go-licenses installed but not found: %w", err)
	}
	return bin, nil
}

func findLicenseFile(baseDir string, packageName string) (string, error) {
	p := filepath.Join(append([]string{baseDir}, strings.Split(packageName, "/")...)...)
	info, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return p, nil
	}

	entries, err := os.ReadDir(p)
	if err != nil {
		return "", err
	}
	candidates := []string{"LICENSE", "LICENSE.txt", "LICENSE.md", "COPYING", "COPYING.txt"}
	for _, candidate := range candidates {
		full := filepath.Join(p, candidate)
		if _, err := os.Stat(full); err == nil {
			return full, nil
		}
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		nameUpper := strings.ToUpper(entry.Name())
		if strings.Contains(nameUpper, "LICENSE") || strings.Contains(nameUpper, "COPYING") {
			return filepath.Join(p, entry.Name()), nil
		}
	}
	return "", fmt.Errorf("license file not found in %s", p)
}
