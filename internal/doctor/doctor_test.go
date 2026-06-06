package doctor

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/hitto/hitsc/internal/config"
)

func TestResultExitCode(t *testing.T) {
	tests := []struct {
		name       string
		summary    Summary
		strict     bool
		wantStatus int
	}{
		{name: "all ok", summary: Summary{OK: 2, Total: 2}, wantStatus: 0},
		{name: "warn non strict", summary: Summary{OK: 1, Warn: 1, Total: 2}, wantStatus: 0},
		{name: "warn strict", summary: Summary{OK: 1, Warn: 1, Total: 2}, strict: true, wantStatus: 1},
		{name: "fail", summary: Summary{OK: 1, Fail: 1, Total: 2}, wantStatus: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := (Result{Summary: tt.summary}).ExitCode(tt.strict)
			if got != tt.wantStatus {
				t.Fatalf("ExitCode()=%d want %d", got, tt.wantStatus)
			}
		})
	}
}

func TestSummaryCountsStatuses(t *testing.T) {
	r := (&runner{checks: []Check{
		{Status: StatusOK},
		{Status: StatusWarn},
		{Status: StatusFail},
		{Status: StatusSkip},
	}}).result()
	if r.Summary.OK != 1 || r.Summary.Warn != 1 || r.Summary.Fail != 1 || r.Summary.Skip != 1 || r.Summary.Total != 4 {
		t.Fatalf("unexpected summary: %+v", r.Summary)
	}
}

func TestFirecrackerVersionEmptyOutputWarns(t *testing.T) {
	dir := t.TempDir()
	fc := filepath.Join(dir, "firecracker")
	if err := os.WriteFile(fc, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	r := &runner{
		ctx: context.Background(),
		cfg: config.Config{FirecrackerBin: fc},
	}
	r.addCommandChecks()
	result := r.result()

	assertCheckStatus(t, result, "command.firecracker", StatusWarn)
}

func TestProblemChecksValidProblem(t *testing.T) {
	dataDir := setupProblemFixture(t, "scripts/check.sh", 10)
	result := Run(context.Background(), config.Config{
		DataDir:        dataDir,
		FirecrackerBin: "/bin/true",
	}, Options{ProblemID: "nginx-001"})

	assertCheckStatus(t, result, "problem.load", StatusOK)
	assertCheckStatus(t, result, "problem.scoring_command", StatusOK)
	assertCheckStatus(t, result, "problem.scoring_timeout", StatusOK)
	assertCheckStatus(t, result, "problem.effective_topology", StatusOK)
	assertCheckStatus(t, result, "problem.effective_topology.network.mgmt", StatusOK)
	assertCheckStatus(t, result, "problem.effective_topology.node.default", StatusOK)
}

func TestProblemChecksMissingScoringCommand(t *testing.T) {
	dataDir := setupProblemFixture(t, "scripts/missing-check.sh", 10)
	result := Run(context.Background(), config.Config{
		DataDir:        dataDir,
		FirecrackerBin: "/bin/true",
	}, Options{ProblemID: "nginx-001"})

	assertCheckStatus(t, result, "problem.load", StatusOK)
	assertCheckStatus(t, result, "problem.scoring_command", StatusFail)
}

func TestProblemChecksScoringTimeout(t *testing.T) {
	dataDir := setupProblemFixture(t, "scripts/check.sh", 600)
	result := Run(context.Background(), config.Config{
		DataDir:        dataDir,
		FirecrackerBin: "/bin/true",
	}, Options{ProblemID: "nginx-001"})

	assertCheckStatus(t, result, "problem.scoring_timeout", StatusWarn)
}

func TestSQLiteQuickCheckUsesReadOnlyOpen(t *testing.T) {
	dataDir := t.TempDir()
	metadataDir := filepath.Join(dataDir, "metadata")
	if err := os.MkdirAll(metadataDir, 0700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(metadataDir, "hitsc.sqlite3")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE smoke (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	result := Run(context.Background(), config.Config{
		DataDir:        dataDir,
		FirecrackerBin: "/bin/true",
	}, Options{})

	assertCheckStatus(t, result, "storage.sqlite_quick_check", StatusOK)
}

func setupProblemFixture(t *testing.T, scoringCommand string, timeout int) string {
	t.Helper()
	dataDir := t.TempDir()
	problemDir := filepath.Join(dataDir, "problems", "nginx-001")
	for _, dir := range []string{
		problemDir,
		filepath.Join(problemDir, "scripts"),
		filepath.Join(dataDir, "kernels"),
		filepath.Join(dataDir, "rootfs"),
	} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	kernelPath := filepath.Join(dataDir, "kernels", "vmlinux")
	rootfsPath := filepath.Join(problemDir, "rootfs.base.ext4")
	checkPath := filepath.Join(problemDir, "scripts", "check.sh")
	for _, path := range []string{kernelPath, rootfsPath} {
		if err := os.WriteFile(path, []byte("fixture"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(checkPath, []byte("#!/usr/bin/env bash\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(problemDir, "problem.yaml"), []byte(`
id: nginx-001
title: nginx broken
image:
  kernel: `+kernelPath+`
  rootfs_template: `+rootfsPath+`
network:
  guest_ip: 172.16.10.2
  host_ip: 172.16.10.1
  prefix: 30
scoring:
  command: `+scoringCommand+`
  timeout_seconds: `+strconv.Itoa(timeout)+`
`), 0644); err != nil {
		t.Fatal(err)
	}
	return dataDir
}

func assertCheckStatus(t *testing.T, result Result, id string, status Status) {
	t.Helper()
	for _, check := range result.Checks {
		if check.ID == id {
			if check.Status != status {
				t.Fatalf("%s status=%s want %s (%+v)", id, check.Status, status, check)
			}
			return
		}
	}
	t.Fatalf("check %s not found in %+v", id, result.Checks)
}
