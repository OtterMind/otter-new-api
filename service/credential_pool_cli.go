package service

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// RunCredentialPoolCLI implements the secure local operator CLI subcommand:
//
//	new-api credential-pool <plan|apply|verify|rotate|revoke|status|migrate-backfill|scrub-channel-key> [flags]
//
// Secrets are resolved exclusively through pinned file: or allowlisted env:
// references; plaintext secrets are never accepted as CLI flags, persisted to
// the database, or printed to stdout/stderr.
func RunCredentialPoolCLI(args []string, stdout, stderr io.Writer) int {
	return runCredentialPoolCLI(args, stdout, stderr, true)
}

// RunCredentialPoolCLIWithDB runs the CLI against an already-initialized DB
// (used in regression tests).
func RunCredentialPoolCLIWithDB(args []string, stdout, stderr io.Writer) int {
	return runCredentialPoolCLI(args, stdout, stderr, false)
}

func runCredentialPoolCLI(args []string, stdout, stderr io.Writer, initDB bool) int {
	if len(args) < 1 {
		printCredentialPoolUsage(stderr)
		return 2
	}
	cmd := args[0]
	cmdArgs := args[1:]

	if cmd == "-h" || cmd == "--help" || cmd == "help" {
		printCredentialPoolUsage(stdout)
		return 0
	}

	allowMigrate, err := cliAllowsMigrate(cmd, cmdArgs)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 2
	}

	if initDB {
		common.InitEnv()
		if err := model.InitCredentialPoolCLIDB(allowMigrate); err != nil {
			fmt.Fprintf(stderr, "init db failed: %v\n", err)
			return 1
		}
		defer func() { _ = model.CloseDB() }()
	}

	operator := strings.TrimSpace(os.Getenv("USER"))
	if operator == "" {
		operator = "local-operator"
	}

	switch cmd {
	case "plan":
		return runCredPoolPlan(cmdArgs, stdout, stderr)
	case "apply":
		return runCredPoolApply(cmdArgs, stdout, stderr, operator)
	case "verify":
		return runCredPoolVerify(cmdArgs, stdout, stderr, operator)
	case "rotate":
		return runCredPoolRotate(cmdArgs, stdout, stderr, operator)
	case "revoke":
		return runCredPoolRevoke(cmdArgs, stdout, stderr, operator)
	case "status":
		return runCredPoolStatus(cmdArgs, stdout, stderr)
	case "migrate-backfill":
		return runCredPoolMigrateBackfill(cmdArgs, stdout, stderr, operator)
	case "scrub-channel-key":
		return runCredPoolScrubChannelKey(cmdArgs, stdout, stderr, operator)
	default:
		fmt.Fprintf(stderr, "unknown credential-pool subcommand %q\n", cmd)
		printCredentialPoolUsage(stderr)
		return 2
	}
}

func cliAllowsMigrate(cmd string, cmdArgs []string) (bool, error) {
	wantsMigrate := false
	for _, arg := range cmdArgs {
		if arg == "--" {
			break
		}
		if arg == "--migrate" || arg == "-migrate" || arg == "--migrate=true" || arg == "-migrate=true" {
			wantsMigrate = true
		}
	}
	if wantsMigrate && (cmd == "plan" || cmd == "status") {
		return false, fmt.Errorf("--migrate is not permitted for read-only command %q", cmd)
	}
	return wantsMigrate, nil
}

func printCredentialPoolUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: new-api credential-pool <command> [flags]")
	fmt.Fprintln(w, "commands:")
	fmt.Fprintln(w, "  plan              --config <manifest.json> [--secret-dir <dir>] [--json]")
	fmt.Fprintln(w, "  apply             --config <manifest.json> [--secret-dir <dir>] [--migrate=false] [--json]")
	fmt.Fprintln(w, "  verify            --version-id <id> [--activate] [--secret-dir <dir>] [--json]")
	fmt.Fprintln(w, "  rotate            --pool <key> --slot <key> --secret-ref <ref> [--expected-revision <n>] [--emergency-revoke-old] [--secret-dir <dir>] [--json]")
	fmt.Fprintln(w, "  revoke            --version-id <id> [--emergency] [--force] [--retention-hours <h>] [--json]")
	fmt.Fprintln(w, "  status            [--pool <key>] [--json]")
	fmt.Fprintln(w, "  migrate-backfill  --channel-id <id> --version-id <id> [--dry-run=true] [--json]")
	fmt.Fprintln(w, "  scrub-channel-key --channel-id <id> [--dry-run=true] [--json]")
}

func cliSecretResolver(secretDirFlag string) SecretResolver {
	r := DefaultSecretResolver()
	if strings.TrimSpace(secretDirFlag) != "" {
		r.SecretDir = strings.TrimSpace(secretDirFlag)
	}
	return r
}

func loadManifestFile(path string) (*CredentialPoolManifest, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("--config is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var manifest CredentialPoolManifest
	if err := common.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("parse config JSON: %w", err)
	}
	return &manifest, nil
}

func writeCLIJSON(w io.Writer, value any) error {
	b, err := common.Marshal(value)
	if err != nil {
		return err
	}
	pretty, err := common.IndentJson(b)
	if err != nil {
		_, err = fmt.Fprintln(w, string(b))
		return err
	}
	_, err = fmt.Fprintln(w, string(pretty))
	return err
}

func runCredPoolPlan(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to declarative credential pool manifest JSON")
	secretDir := fs.String("secret-dir", "", "override trusted secret mount directory")
	asJSON := fs.Bool("json", true, "emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	manifest, err := loadManifestFile(*configPath)
	if err != nil {
		fmt.Fprintf(stderr, "plan failed: %v\n", err)
		return 1
	}
	plan, err := PlanCredentialPoolManifest(manifest, cliSecretResolver(*secretDir))
	if err != nil {
		fmt.Fprintf(stderr, "plan failed: %v\n", err)
		return 1
	}
	if *asJSON {
		_ = writeCLIJSON(stdout, plan)
		return 0
	}
	fmt.Fprintf(stdout, "plan ok: pools_create=%d pools_update=%d slots_create=%d versions_create=%d channel_bindings=%d\n",
		len(plan.PoolsToCreate), len(plan.PoolsToUpdate), len(plan.SlotsToCreate), len(plan.VersionsToCreate), len(plan.ChannelBindings))
	return 0
}

func runCredPoolApply(args []string, stdout, stderr io.Writer, operator string) int {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to declarative credential pool manifest JSON")
	secretDir := fs.String("secret-dir", "", "override trusted secret mount directory")
	_ = fs.Bool("migrate", false, "explicitly allow schema AutoMigrate during CLI startup")
	asJSON := fs.Bool("json", true, "emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	manifest, err := loadManifestFile(*configPath)
	if err != nil {
		fmt.Fprintf(stderr, "apply failed: %v\n", err)
		return 1
	}
	plan, err := ApplyCredentialPoolManifest(manifest, cliSecretResolver(*secretDir), operator)
	if err != nil {
		fmt.Fprintf(stderr, "apply failed: %v\n", err)
		return 1
	}
	if *asJSON {
		_ = writeCLIJSON(stdout, plan)
		return 0
	}
	fmt.Fprintf(stdout, "apply ok: pools=%d/%d versions_created=%d channel_bindings=%d\n",
		len(plan.PoolsToCreate), len(plan.PoolsToUpdate), len(plan.VersionsToCreate), len(plan.ChannelBindings))
	return 0
}

func runCredPoolVerify(args []string, stdout, stderr io.Writer, operator string) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	versionID := fs.Int64("version-id", 0, "credential version ID to verify")
	activate := fs.Bool("activate", false, "activate version on its slot after verification succeeds")
	secretDir := fs.String("secret-dir", "", "override trusted secret mount directory")
	asJSON := fs.Bool("json", true, "emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *versionID <= 0 {
		fmt.Fprintln(stderr, "verify failed: --version-id is required")
		return 2
	}
	ver, err := VerifyCredentialVersion(*versionID, *activate, cliSecretResolver(*secretDir), operator)
	if err != nil {
		fmt.Fprintf(stderr, "verify failed: %v\n", err)
		return 1
	}
	out := CredentialVersionStatusItem{
		ID:                ver.ID,
		Version:           ver.Version,
		State:             ver.State,
		SecretRef:         ver.SecretRef,
		FingerprintPrefix: fingerprintPrefix(ver.SecretFingerprint),
		VerifiedAt:        ver.VerifiedAt,
		CreatedAt:         ver.CreatedAt,
	}
	if *asJSON {
		_ = writeCLIJSON(stdout, out)
		return 0
	}
	fmt.Fprintf(stdout, "verified version_id=%d state=%s fp=%s\n", out.ID, out.State, out.FingerprintPrefix)
	return 0
}

func runCredPoolRotate(args []string, stdout, stderr io.Writer, operator string) int {
	fs := flag.NewFlagSet("rotate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	poolKey := fs.String("pool", "", "pool key")
	slotKey := fs.String("slot", "", "slot key")
	secretRef := fs.String("secret-ref", "", "pinned versioned secret reference (file:... or allowlisted env:...)")
	expectedRev := fs.Int64("expected-revision", -1, "optimistic concurrency expected pool revision")
	emergencyRevokeOld := fs.Bool("emergency-revoke-old", false, "immediately revoke previous version instead of draining")
	secretDir := fs.String("secret-dir", "", "override trusted secret mount directory")
	asJSON := fs.Bool("json", true, "emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*poolKey) == "" || strings.TrimSpace(*slotKey) == "" || strings.TrimSpace(*secretRef) == "" {
		fmt.Fprintln(stderr, "rotate failed: --pool, --slot, and --secret-ref are required")
		return 2
	}
	var expectedPtr *int64
	if *expectedRev >= 0 {
		rev := *expectedRev
		expectedPtr = &rev
	}
	res, err := RotateCredentialSlot(*poolKey, *slotKey, *secretRef, expectedPtr, *emergencyRevokeOld, cliSecretResolver(*secretDir), operator)
	if err != nil {
		fmt.Fprintf(stderr, "rotate failed: %v\n", err)
		return 1
	}
	if *asJSON {
		_ = writeCLIJSON(stdout, res)
		return 0
	}
	fmt.Fprintf(stdout, "rotated %s/%s: prev=%d(%s) new=%d(v%d) revision=%d\n",
		res.PoolKey, res.SlotKey, res.PreviousVersion, res.PreviousState, res.NewVersionID, res.NewVersionNumber, res.NewRevision)
	return 0
}

func runCredPoolRevoke(args []string, stdout, stderr io.Writer, operator string) int {
	fs := flag.NewFlagSet("revoke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	versionID := fs.Int64("version-id", 0, "credential version ID to retire or revoke")
	emergency := fs.Bool("emergency", false, "emergency immediate revocation (leaked credential)")
	force := fs.Bool("force", false, "bypass blocker guard")
	retentionHours := fs.Int64("retention-hours", 24, "recent task retention window to display in blocker report")
	asJSON := fs.Bool("json", true, "emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *versionID <= 0 {
		fmt.Fprintln(stderr, "revoke failed: --version-id is required")
		return 2
	}
	blockers, err := RetireOrRevokeCredentialVersion(*versionID, *emergency, *force, *retentionHours*3600, operator)
	if err != nil {
		if blockers != nil && *asJSON {
			_ = writeCLIJSON(stderr, map[string]any{"error": err.Error(), "blockers": blockers})
		} else {
			fmt.Fprintf(stderr, "revoke failed: %v\n", err)
		}
		return 1
	}
	if *asJSON {
		_ = writeCLIJSON(stdout, map[string]any{"status": "ok", "emergency": *emergency, "blockers": blockers})
		return 0
	}
	fmt.Fprintf(stdout, "version_id=%d updated (emergency=%t)\n", *versionID, *emergency)
	return 0
}

func runCredPoolStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	poolKey := fs.String("pool", "", "optional pool key filter")
	asJSON := fs.Bool("json", true, "emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	report, err := GetCredentialPoolStatusReport(strings.TrimSpace(*poolKey))
	if err != nil {
		fmt.Fprintf(stderr, "status failed: %v\n", err)
		return 1
	}
	if *asJSON {
		_ = writeCLIJSON(stdout, report)
		return 0
	}
	fmt.Fprintf(stdout, "credential_pool enabled=%t health_enforce=%t pools=%d\n", report.Enabled, report.HealthEnforce, len(report.Pools))
	for _, p := range report.Pools {
		fmt.Fprintf(stdout, "  pool=%s provider=%s status=%s rev=%d channels=%d slots=%d\n",
			p.PoolKey, p.Provider, p.Status, p.Revision, p.BoundChannels, len(p.Slots))
	}
	return 0
}

func runCredPoolMigrateBackfill(args []string, stdout, stderr io.Writer, operator string) int {
	fs := flag.NewFlagSet("migrate-backfill", flag.ContinueOnError)
	fs.SetOutput(stderr)
	channelID := fs.Int("channel-id", 0, "single-key channel ID")
	versionID := fs.Int64("version-id", 0, "provable credential version ID to bind historical tasks")
	dryRun := fs.Bool("dry-run", true, "preview count without updating rows")
	asJSON := fs.Bool("json", true, "emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if _, err := secretFingerprintKey(); err != nil {
		fmt.Fprintf(stderr, "migrate-backfill failed: %v (set %s)\n", err, common.CredentialPoolFingerprintKeyEnv)
		return 1
	}
	affected, err := model.BackfillChannelTasksCredentialVersion(*channelID, *versionID, *dryRun)
	if err != nil {
		fmt.Fprintf(stderr, "migrate-backfill failed: %v\n", err)
		return 1
	}
	if !*dryRun {
		recordCredentialPoolAudit("credential_pool.migrate_backfill", operator, true, map[string]any{
			"channel_id": *channelID,
			"version_id": *versionID,
			"affected":   affected,
		})
	}
	if *asJSON {
		_ = writeCLIJSON(stdout, map[string]any{"channel_id": *channelID, "version_id": *versionID, "dry_run": *dryRun, "affected_tasks": affected})
		return 0
	}
	fmt.Fprintf(stdout, "migrate-backfill channel=%d version=%d dry_run=%t affected=%d\n", *channelID, *versionID, *dryRun, affected)
	return 0
}

func runCredPoolScrubChannelKey(args []string, stdout, stderr io.Writer, operator string) int {
	fs := flag.NewFlagSet("scrub-channel-key", flag.ContinueOnError)
	fs.SetOutput(stderr)
	channelID := fs.Int("channel-id", 0, "pooled channel ID whose legacy plaintext key copy should be scrubbed")
	dryRun := fs.Bool("dry-run", true, "verify blockers without modifying channel")
	asJSON := fs.Bool("json", true, "emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	blockers, err := model.ScrubPooledChannelPlaintextKey(*channelID, *dryRun)
	if err != nil {
		fmt.Fprintf(stderr, "scrub-channel-key failed: %v\n", err)
		return 1
	}
	if !*dryRun {
		recordCredentialPoolAudit("credential_pool.scrub_channel_key", operator, true, map[string]any{
			"channel_id": *channelID,
		})
	}
	if *asJSON {
		_ = writeCLIJSON(stdout, map[string]any{"channel_id": *channelID, "dry_run": *dryRun, "unresolved_legacy_tasks": blockers})
		return 0
	}
	fmt.Fprintf(stdout, "scrub-channel-key channel=%d dry_run=%t ok\n", *channelID, *dryRun)
	return 0
}
