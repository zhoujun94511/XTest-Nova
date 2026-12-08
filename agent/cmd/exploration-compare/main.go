package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/evaluation"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

func main() {
	baselinePath := flag.String("baseline", "", "baseline JSON report")
	candidatePath := flag.String("candidate", "", "candidate JSON report")
	nexusLog := flag.String("nexus-log", "", "legacy Nexus text log to import")
	novaRun := flag.String("nova-run", "", "Nova persisted run manifest to import")
	goRun := flag.String("go-run", "", "Go exploration artifact directory")
	statePath := flag.String("state", "", "native Go exploration state snapshot (defaults to state.json in -go-run)")
	requireFullDuration := flag.Bool("require-full-duration", false, "require the imported run or comparison candidate to reach its configured time limit")
	samples := flag.String("health-samples", "", "session-relative health samples as JSON array or JSONL")
	totals := flag.String("health-totals", "", "session-relative health counters timestamped at run end")
	gap := flag.Duration("max-sample-gap", 90*time.Second, "largest observed health sampling interval")
	scenarioFile := flag.String("scenario-file", "", "scenario JSON file to validate")
	auditFile := flag.String("audit-scenario", "", "apply safety requirements from this scenario to an imported run or comparison")
	determinism := flag.String("determinism", "", "comma-separated Nova reports to check")
	normalize := flag.String("normalize", "", "run report to convert to its reproducible golden form")
	outPath := flag.String("out", "", "output JSON path; stdout when empty")
	scenario := flag.String("scenario", "", "scenario name for Nexus import")
	packageName := flag.String("package", "", "target package for Nexus import")
	engineVersion := flag.String("engine-version", "", "engine version recorded on import")
	seed := flag.Int64("seed", 0, "seed recorded on Nexus import")
	durationMillis := flag.Int64("duration-millis", 0, "wall-clock budget recorded on Nexus import")
	tolerance := flag.Float64("coverage-tolerance", 0, "allowed activity coverage regression in percentage points")
	breadthTolerance := flag.Float64("breadth-tolerance", evaluation.DefaultBreadthTolerancePercent, "allowed relative decrease (%) in distinct semantic transitions over equal time or step windows")
	flag.Parse()
	if *requireFullDuration && ((*goRun == "" && *novaRun == "" && *candidatePath == "") ||
		*normalize != "" || *scenarioFile != "" || *determinism != "" || *nexusLog != "") {
		check(fmt.Errorf("-require-full-duration requires a Nova run import or a baseline/candidate comparison"))
	}
	var audit evaluation.Scenario
	if *auditFile != "" {
		if (*goRun == "" && *novaRun == "" && *candidatePath == "") || *normalize != "" || *scenarioFile != "" || *determinism != "" || *nexusLog != "" {
			check(fmt.Errorf("-audit-scenario requires an imported run or a baseline/candidate comparison"))
		}
		audit.Config = exploration.DefaultConfig()
		readJSON(*auditFile, &audit)
		check(audit.Validate())
	}
	check(evaluation.ValidateBreadthTolerance(*breadthTolerance))
	if *statePath != "" && *goRun == "" {
		check(fmt.Errorf("-state requires -go-run"))
	}
	if *goRun != "" && *novaRun != "" {
		check(fmt.Errorf("choose one of -go-run and -nova-run"))
	}
	if (*samples != "" || *totals != "") && *goRun == "" && *novaRun == "" {
		check(fmt.Errorf("health evidence requires -go-run or -nova-run"))
	}
	var result any
	if *normalize != "" {
		var report evaluation.RunReport
		readJSON(*normalize, &report)
		result = evaluation.NormalizeForGolden(report)
	} else if *scenarioFile != "" {
		scenario := evaluation.Scenario{Config: exploration.DefaultConfig()}
		readJSON(*scenarioFile, &scenario)
		check(scenario.Validate())
		result = scenario
	} else if *determinism != "" {
		paths := strings.Split(*determinism, ",")
		reports := make([]evaluation.RunReport, 0, len(paths))
		for _, path := range paths {
			var report evaluation.RunReport
			readJSON(strings.TrimSpace(path), &report)
			reports = append(reports, report)
		}
		result = evaluation.CheckDeterminism(reports)
	} else if *nexusLog != "" {
		content, err := os.ReadFile(*nexusLog)
		check(err)
		result = evaluation.ParseNexusLog(string(content), evaluation.NexusOptions{Scenario: *scenario, Package: *packageName, EngineVersion: *engineVersion, Seed: *seed, DurationMillis: *durationMillis})
	} else if *goRun != "" || *novaRun != "" {
		var report evaluation.RunReport
		var err error
		if *goRun != "" {
			report, err = importGoRun(*goRun, *statePath, *scenario, *engineVersion)
		} else {
			report, err = importRunner(*novaRun, *scenario, *engineVersion)
		}
		check(err)
		report.Health, err = importHealth(*samples, *totals, *goRun, report.StartedAt, report.EndedAt, *gap)
		check(err)
		check(audit.ApplySafetyAudit(&report))
		if *requireFullDuration {
			report.ApplyFullDurationRequirement()
		}
		result = report
	} else {
		if *baselinePath == "" || *candidatePath == "" {
			check(fmt.Errorf("provide -normalize, -scenario-file, -determinism, -nexus-log, -nova-run, -go-run, or both -baseline and -candidate"))
		}
		var baseline, candidate evaluation.RunReport
		readJSON(*baselinePath, &baseline)
		readJSON(*candidatePath, &candidate)
		check(audit.ApplySafetyAudit(&candidate))
		if *requireFullDuration {
			candidate.ApplyFullDurationRequirement()
		}
		result = evaluation.CompareWithTolerances(baseline, candidate, *tolerance, *breadthTolerance)
	}
	content, err := evaluation.Marshal(result)
	check(err)
	content = append(content, '\n')
	if *outPath == "" {
		_, err = os.Stdout.Write(content)
	} else {
		err = os.WriteFile(*outPath, content, 0o644)
	}
	check(err)
}

func readJSON(path string, value any) {
	content, err := os.ReadFile(path)
	check(err)
	check(json.Unmarshal(content, value))
}

func check(err error) {
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
