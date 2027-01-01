package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLuPrograms(t *testing.T) {
	cmd := exec.Command("go", "build", "-o", "lucc.exe", ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Failed to build lucc: %v\n%s", err, string(out))
	}
	defer os.Remove("lucc.exe")

	testsDir := "tests"
	files, err := os.ReadDir(testsDir)
	if err != nil {
		t.Fatalf("Failed to read tests directory: %v", err)
	}

	var luFiles []string
	for _, file := range files {
		if filepath.Ext(file.Name()) == ".lu" {
			luFiles = append(luFiles, file.Name())
		}
	}
	sort.Strings(luFiles)

	if len(luFiles) == 0 {
		t.Fatal("No .lu tests found in tests/")
	}

	for _, name := range luFiles {
		name := name
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(testsDir, name)
			expected, err := expectedOutputFromFile(path)
			if err != nil {
				t.Fatalf("Failed to parse expected output from %s: %v", path, err)
			}
			if expected == "" {
				t.Fatalf("Missing expectations in %s (add lines like: -- EXPECT: value)", path)
			}

			runCmd := exec.Command(".\\lucc.exe", "run", path)
			var out bytes.Buffer
			var stderr bytes.Buffer
			runCmd.Stdout = &out
			runCmd.Stderr = &stderr

			if err := runCmd.Run(); err != nil {
				t.Fatalf("Failed to run %s: %v\nstderr:\n%s", path, err, stderr.String())
			}

			actual := normalizeOutput(out.String())
			want := normalizeOutput(expected)
			if actual != want {
				t.Fatalf("Output mismatch for %s\nwant:\n%s\n\ngot:\n%s", name, want, actual)
			}
		})
	}
}

func TestLoop10MPerformance(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping perf test in short mode")
	}

	cmd := exec.Command("go", "build", "-o", "lucc.exe", ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Failed to build lucc: %v\n%s", err, string(out))
	}
	defer os.Remove("lucc.exe")

	start := time.Now()
	runCmd := exec.Command(".\\lucc.exe", "run", "tests/perf/loop10m.lu")
	var out bytes.Buffer
	var stderr bytes.Buffer
	runCmd.Stdout = &out
	runCmd.Stderr = &stderr
	if err := runCmd.Run(); err != nil {
		t.Fatalf("perf run failed: %v\nstderr:\n%s", err, stderr.String())
	}
	elapsed := time.Since(start)

	actual := normalizeOutput(out.String())
	if actual != "10000000.000000" {
		t.Fatalf("Unexpected perf output, want 10000000.000000 got %q", actual)
	}

	t.Logf("loop10m_total_ms=%.2f", float64(elapsed.Microseconds())/1000.0)

	if maxMsRaw := strings.TrimSpace(os.Getenv("LU_MAX_LOOP10M_MS")); maxMsRaw != "" {
		maxMs, err := strconv.ParseFloat(maxMsRaw, 64)
		if err != nil {
			t.Fatalf("invalid LU_MAX_LOOP10M_MS=%q: %v", maxMsRaw, err)
		}
		if float64(elapsed.Microseconds())/1000.0 > maxMs {
			t.Fatalf("loop10m too slow: %.2fms > %.2fms", float64(elapsed.Microseconds())/1000.0, maxMs)
		}
	}
}

func BenchmarkLoop10M(b *testing.B) {
	cmd := exec.Command("go", "build", "-o", "lucc.exe", ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		b.Fatalf("Failed to build lucc: %v\n%s", err, string(out))
	}
	defer os.Remove("lucc.exe")

	for i := 0; i < b.N; i++ {
		runCmd := exec.Command(".\\lucc.exe", "run", "tests/perf/loop10m.lu")
		if out, err := runCmd.CombinedOutput(); err != nil {
			b.Fatalf("perf run failed: %v\n%s", err, string(out))
		}
	}
}

func expectedOutputFromFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	const marker = "-- EXPECT:"
	var lines []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, marker) {
			lines = append(lines, strings.TrimSpace(strings.TrimPrefix(line, marker)))
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("scan %s: %w", path, err)
	}
	return strings.Join(lines, "\n"), nil
}

func normalizeOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimSpace(s)
}
