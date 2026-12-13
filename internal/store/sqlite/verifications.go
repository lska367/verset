package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const verificationBundleColumns = `
	id, repo_id, stack_id, change_id, change_revision_id, intent_id, agent_run_id,
	commit_sha, tree_sha, runner_kind, status, triggered_by_user_id, triggered_by_agent_id,
	triggered_by_token_id,
	environment_digest, network_policy, command_json, dagger_cache_hit, exit_code, duration_ms,
	tests_total, tests_passed, tests_failed, tests_skipped, coverage_delta_pct,
	flaky_tests_json, sast_summary_json, stdout_blob_sha256, stdout_size_bytes,
	stderr_blob_sha256, stderr_size_bytes, artifacts_json, attestation_format,
	attestation_blob_sha256, external_run_url, diagnostics_json, coverage_report_json,
	started_at, finished_at, created_at, updated_at`

func scanVerificationBundle(sc rowScanner) (*domain.VerificationBundle, error) {
	var (
		vb              domain.VerificationBundle
		intentID        sql.NullString
		agentRunID      sql.NullString
		runnerKind      string
		status          string
		trigUserID      sql.NullString
		trigAgentID     sql.NullString
		trigTokenID     sql.NullString
		netPolicy       string
		commandRaw      string
		cacheHit        int
		exitCode        sql.NullInt64
		durationMS      sql.NullInt64
		covDelta        sql.NullFloat64
		flakyRaw        string
		stdoutBlob      sql.NullString
		stderrBlob      sql.NullString
		artifactsRaw    string
		attestFmt       string
		attestBlob      sql.NullString
		extURL          sql.NullString
		diagnosticsRaw  string
		coverageRaw     string
		startedAt       sql.NullString
		finishedAt      sql.NullString
	)
	err := sc.Scan(
		&vb.ID,
		&vb.RepoID,
		&vb.StackID,
		&vb.ChangeID,
		&vb.ChangeRevisionID,
		&intentID,
		&agentRunID,
		&vb.CommitSHA,
		&vb.TreeSHA,
		&runnerKind,
		&status,
		&trigUserID,
		&trigAgentID,
		&trigTokenID,
		&vb.EnvironmentDigest,
		&netPolicy,
		&commandRaw,
		&cacheHit,
		&exitCode,
		&durationMS,
		&vb.TestsTotal,
		&vb.TestsPassed,
		&vb.TestsFailed,
		&vb.TestsSkipped,
		&covDelta,
		&flakyRaw,
		&vb.SASTSummaryJSON,
		&stdoutBlob,
		&vb.StdoutSizeBytes,
		&stderrBlob,
		&vb.StderrSizeBytes,
		&artifactsRaw,
		&attestFmt,
		&attestBlob,
		&extURL,
		&diagnosticsRaw,
		&coverageRaw,
		&startedAt,
		&finishedAt,
		&vb.CreatedAt,
		&vb.UpdatedAt,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	vb.IntentID = strPtr(intentID)
	vb.AgentRunID = strPtr(agentRunID)
	vb.RunnerKind = domain.RunnerKind(runnerKind)
	vb.Status = domain.VerificationStatus(status)
	vb.TriggeredByUserID = strPtr(trigUserID)
	vb.TriggeredByAgentID = strPtr(trigAgentID)
	vb.TriggeredByTokenID = strPtr(trigTokenID)
	vb.NetworkPolicy = domain.NetworkPolicy(netPolicy)
	vb.DaggerCacheHit = cacheHit == 1
	vb.ExitCode = intPtr(exitCode)
	vb.DurationMS = int64Ptr(durationMS)
	vb.CoverageDeltaPct = float64Ptr(covDelta)
	vb.StdoutBlobSHA256 = strPtr(stdoutBlob)
	vb.StderrBlobSHA256 = strPtr(stderrBlob)
	vb.AttestationFormat = domain.AttestationFormat(attestFmt)
	vb.AttestationBlobSHA256 = strPtr(attestBlob)
	vb.ExternalRunURL = strPtr(extURL)
	vb.StartedAt = strPtr(startedAt)
	vb.FinishedAt = strPtr(finishedAt)

	if err := unmarshalJSONSlice(commandRaw, &vb.Command); err != nil {
		return nil, err
	}
	if err := unmarshalJSONSlice(flakyRaw, &vb.FlakyTests); err != nil {
		return nil, err
	}
	if err := unmarshalJSONSlice(artifactsRaw, &vb.Artifacts); err != nil {
		return nil, err
	}
	if err := unmarshalJSONSlice(diagnosticsRaw, &vb.Diagnostics); err != nil {
		return nil, err
	}
	if trimmed := strings.TrimSpace(coverageRaw); trimmed != "" && trimmed != "{}" && trimmed != "null" {
		var cr domain.CoverageReport
		if err := json.Unmarshal([]byte(trimmed), &cr); err != nil {
			return nil, fmt.Errorf("sqlite: unmarshal coverage_report_json: %w", err)
		}
		vb.CoverageReport = &cr
	}
	return &vb, nil
}

func marshalCoverageReport(cr *domain.CoverageReport) (string, error) {
	if cr == nil {
		return "{}", nil
	}
	raw, err := json.Marshal(cr)
	if err != nil {
		return "", fmt.Errorf("%w: marshal coverage report: %v", domain.ErrInvalidInput, err)
	}
	return string(raw), nil
}

// CreateVerificationBundle inserts a new verification bundle bound to (change_id, tree_sha)
// and refreshes changes.latest_verification_status when tree_sha matches current_tree_sha.
func (s *Store) CreateVerificationBundle(ctx context.Context, bundle *domain.VerificationBundle) error {
	if bundle == nil || strings.TrimSpace(bundle.ID) == "" || strings.TrimSpace(bundle.RepoID) == "" ||
		strings.TrimSpace(bundle.StackID) == "" || strings.TrimSpace(bundle.ChangeID) == "" ||
		strings.TrimSpace(bundle.ChangeRevisionID) == "" || strings.TrimSpace(bundle.CommitSHA) == "" ||
		strings.TrimSpace(bundle.TreeSHA) == "" {
		return fmt.Errorf("%w: verification bundle required identifiers missing", domain.ErrInvalidInput)
	}
	if !bundle.RunnerKind.Valid() || !bundle.Status.Valid() || !bundle.NetworkPolicy.Valid() || !bundle.AttestationFormat.Valid() {
		return fmt.Errorf("%w: invalid verification bundle enum", domain.ErrInvalidInput)
	}

	commandRaw, err := marshalJSONSlice(bundle.Command)
	if err != nil {
		return err
	}
	flakyRaw, err := marshalJSONSlice(bundle.FlakyTests)
	if err != nil {
		return err
	}
	artifactsRaw, err := marshalJSONSlice(bundle.Artifacts)
	if err != nil {
		return err
	}
	diagnosticsRaw, err := marshalJSONSlice(bundle.Diagnostics)
	if err != nil {
		return err
	}
	coverageRaw, err := marshalCoverageReport(bundle.CoverageReport)
	if err != nil {
		return err
	}

	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		_, err := st.w().ExecContext(ctx, `
			INSERT INTO verification_bundles (
				id, repo_id, stack_id, change_id, change_revision_id, intent_id, agent_run_id,
				commit_sha, tree_sha, runner_kind, status, triggered_by_user_id, triggered_by_agent_id,
				triggered_by_token_id,
				environment_digest, network_policy, command_json, dagger_cache_hit, exit_code, duration_ms,
				tests_total, tests_passed, tests_failed, tests_skipped, coverage_delta_pct,
				flaky_tests_json, sast_summary_json, stdout_blob_sha256, stdout_size_bytes,
				stderr_blob_sha256, stderr_size_bytes, artifacts_json, attestation_format,
				attestation_blob_sha256, external_run_url, diagnostics_json, coverage_report_json,
				started_at, finished_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			bundle.ID,
			bundle.RepoID,
			bundle.StackID,
			bundle.ChangeID,
			bundle.ChangeRevisionID,
			nullStr(bundle.IntentID),
			nullStr(bundle.AgentRunID),
			bundle.CommitSHA,
			bundle.TreeSHA,
			string(bundle.RunnerKind),
			string(bundle.Status),
			nullStr(bundle.TriggeredByUserID),
			nullStr(bundle.TriggeredByAgentID),
			nullStr(bundle.TriggeredByTokenID),
			bundle.EnvironmentDigest,
			string(bundle.NetworkPolicy),
			commandRaw,
			boolToInt(bundle.DaggerCacheHit),
			nullInt(bundle.ExitCode),
			nullInt64(bundle.DurationMS),
			bundle.TestsTotal,
			bundle.TestsPassed,
			bundle.TestsFailed,
			bundle.TestsSkipped,
			nullFloat64(bundle.CoverageDeltaPct),
			flakyRaw,
			defaultJSONObject(bundle.SASTSummaryJSON),
			nullStr(bundle.StdoutBlobSHA256),
			bundle.StdoutSizeBytes,
			nullStr(bundle.StderrBlobSHA256),
			bundle.StderrSizeBytes,
			artifactsRaw,
			string(bundle.AttestationFormat),
			nullStr(bundle.AttestationBlobSHA256),
			nullStr(bundle.ExternalRunURL),
			diagnosticsRaw,
			coverageRaw,
			nullStr(bundle.StartedAt),
			nullStr(bundle.FinishedAt),
			bundle.CreatedAt,
			bundle.UpdatedAt,
		)
		if err != nil {
			return mapErr(err)
		}

		_, err = st.w().ExecContext(ctx, `
			UPDATE changes
			SET latest_verification_status = ?, updated_at = ?
			WHERE id = ? AND current_tree_sha = ?`,
			string(bundle.Status), bundle.UpdatedAt, bundle.ChangeID, bundle.TreeSHA,
		)
		return mapErr(err)
	})
}

// GetVerificationBundleByID fetches a VerificationBundle by UUIDv7 ID.
func (s *Store) GetVerificationBundleByID(ctx context.Context, id string) (*domain.VerificationBundle, error) {
	row := s.r().QueryRowContext(ctx, `SELECT `+verificationBundleColumns+` FROM verification_bundles WHERE id = ?`, id)
	return scanVerificationBundle(row)
}

// GetLatestVerificationBundle fetches the latest bundle matching (change_id, tree_sha).
func (s *Store) GetLatestVerificationBundle(ctx context.Context, changeID, treeSHA string) (*domain.VerificationBundle, error) {
	row := s.r().QueryRowContext(ctx, `
		SELECT `+verificationBundleColumns+`
		FROM verification_bundles
		WHERE change_id = ? AND tree_sha = ?
		ORDER BY created_at DESC, id DESC
		LIMIT 1`, changeID, treeSHA,
	)
	return scanVerificationBundle(row)
}

// ListVerificationBundlesByChange lists all verification bundles recorded for a Change newest-first.
func (s *Store) ListVerificationBundlesByChange(ctx context.Context, changeID string) ([]domain.VerificationBundle, error) {
	rows, err := s.r().QueryContext(ctx, `
		SELECT `+verificationBundleColumns+`
		FROM verification_bundles
		WHERE change_id = ?
		ORDER BY created_at DESC, id DESC`, changeID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	var out []domain.VerificationBundle
	for rows.Next() {
		item, err := scanVerificationBundle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// UpdateVerificationBundleStatus updates an existing VerificationBundle according to
// the verification state machine (pending -> passed|failed|flaky, failed -> flaky)
// and syncs changes.latest_verification_status if it is the latest bundle for current_tree_sha.
func (s *Store) UpdateVerificationBundleStatus(ctx context.Context, bundle *domain.VerificationBundle) error {
	if bundle == nil || strings.TrimSpace(bundle.ID) == "" {
		return fmt.Errorf("%w: verification bundle id is required", domain.ErrInvalidInput)
	}
	if !bundle.Status.Valid() || !bundle.NetworkPolicy.Valid() || !bundle.AttestationFormat.Valid() {
		return fmt.Errorf("%w: invalid verification bundle enum", domain.ErrInvalidInput)
	}
	commandRaw, err := marshalJSONSlice(bundle.Command)
	if err != nil {
		return err
	}
	flakyRaw, err := marshalJSONSlice(bundle.FlakyTests)
	if err != nil {
		return err
	}
	artifactsRaw, err := marshalJSONSlice(bundle.Artifacts)
	if err != nil {
		return err
	}
	diagnosticsRaw, err := marshalJSONSlice(bundle.Diagnostics)
	if err != nil {
		return err
	}
	coverageRaw, err := marshalCoverageReport(bundle.CoverageReport)
	if err != nil {
		return err
	}

	return s.WithTx(ctx, func(tx domain.Store) error {
		st := tx.(*Store)
		var (
			curStatusRaw string
			changeID     string
			treeSHA      string
		)
		err := st.w().QueryRowContext(ctx,
			`SELECT status, change_id, tree_sha FROM verification_bundles WHERE id = ?`,
			bundle.ID,
		).Scan(&curStatusRaw, &changeID, &treeSHA)
		if err != nil {
			return mapErr(err)
		}
		curStatus := domain.VerificationStatus(curStatusRaw)
		if curStatus != bundle.Status && !domain.CanTransitionVerification(curStatus, bundle.Status) {
			return fmt.Errorf("%w: verification bundle %s -> %s", domain.ErrInvalidTransition, curStatus, bundle.Status)
		}

		res, err := st.w().ExecContext(ctx, `
			UPDATE verification_bundles SET
				status = ?,
				environment_digest = ?,
				network_policy = ?,
				command_json = ?,
				dagger_cache_hit = ?,
				exit_code = ?,
				duration_ms = ?,
				tests_total = ?,
				tests_passed = ?,
				tests_failed = ?,
				tests_skipped = ?,
				coverage_delta_pct = ?,
				flaky_tests_json = ?,
				sast_summary_json = ?,
				stdout_blob_sha256 = ?,
				stdout_size_bytes = ?,
				stderr_blob_sha256 = ?,
				stderr_size_bytes = ?,
				artifacts_json = ?,
				attestation_format = ?,
				attestation_blob_sha256 = ?,
				external_run_url = ?,
				diagnostics_json = ?,
				coverage_report_json = ?,
				started_at = ?,
				finished_at = ?,
				updated_at = ?
			WHERE id = ?`,
			string(bundle.Status),
			bundle.EnvironmentDigest,
			string(bundle.NetworkPolicy),
			commandRaw,
			boolToInt(bundle.DaggerCacheHit),
			nullInt(bundle.ExitCode),
			nullInt64(bundle.DurationMS),
			bundle.TestsTotal,
			bundle.TestsPassed,
			bundle.TestsFailed,
			bundle.TestsSkipped,
			nullFloat64(bundle.CoverageDeltaPct),
			flakyRaw,
			defaultJSONObject(bundle.SASTSummaryJSON),
			nullStr(bundle.StdoutBlobSHA256),
			bundle.StdoutSizeBytes,
			nullStr(bundle.StderrBlobSHA256),
			bundle.StderrSizeBytes,
			artifactsRaw,
			string(bundle.AttestationFormat),
			nullStr(bundle.AttestationBlobSHA256),
			nullStr(bundle.ExternalRunURL),
			diagnosticsRaw,
			coverageRaw,
			nullStr(bundle.StartedAt),
			nullStr(bundle.FinishedAt),
			bundle.UpdatedAt,
			bundle.ID,
		)
		if err != nil {
			return mapErr(err)
		}
		if err := requireAffected(res); err != nil {
			return err
		}

		var latestID string
		if err := st.w().QueryRowContext(ctx, `
			SELECT id FROM verification_bundles
			WHERE change_id = ? AND tree_sha = ?
			ORDER BY created_at DESC, id DESC
			LIMIT 1`, changeID, treeSHA,
		).Scan(&latestID); err == nil && latestID == bundle.ID {
			if _, err := st.w().ExecContext(ctx, `
				UPDATE changes
				SET latest_verification_status = ?, updated_at = ?
				WHERE id = ? AND current_tree_sha = ?`,
				string(bundle.Status), bundle.UpdatedAt, changeID, treeSHA,
			); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
}

// CountVerificationRunsByToken counts distinct verification bundles initiated under tokenID,
// covering direct triggered_by_token_id links, linked agent_runs, and audit_events('verify.triggered')
// records without double-counting.
func (s *Store) CountVerificationRunsByToken(ctx context.Context, tokenID string) (int, error) {
	var count int
	err := s.r().QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT id) FROM (
			SELECT vb.id AS id
			FROM verification_bundles vb
			WHERE vb.triggered_by_token_id = ?
			UNION ALL
			SELECT vb.id AS id
			FROM verification_bundles vb
			JOIN agent_runs ar ON ar.id = vb.agent_run_id
			WHERE ar.capability_token_id = ?
			UNION ALL
			SELECT ae.resource_id AS id
			FROM audit_events ae
			WHERE ae.capability_token_id = ?
			  AND ae.resource_type = 'verification_bundle'
			  AND ae.event_type IN ('verify.triggered', 'verification.triggered')
			  AND ae.outcome IN ('allowed', 'succeeded')
			  AND ae.resource_id IS NOT NULL
		)`, tokenID, tokenID, tokenID,
	).Scan(&count)
	if err != nil {
		return 0, mapErr(err)
	}
	return count, nil
}

// CountActiveVerificationsForToken counts currently in-flight ('pending') verification bundles
// attributed to capability tokenID across direct triggered_by_token_id, linked agent_runs,
// and verification trigger audit records without double-counting.
func (s *Store) CountActiveVerificationsForToken(ctx context.Context, tokenID string) (int, error) {
	var count int
	err := s.r().QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT vb.id)
		FROM verification_bundles vb
		WHERE vb.status = 'pending'
		  AND (
		      vb.triggered_by_token_id = ?
		      OR EXISTS (
		          SELECT 1 FROM agent_runs ar
		          WHERE ar.id = vb.agent_run_id AND ar.capability_token_id = ?
		      )
		      OR EXISTS (
		          SELECT 1 FROM audit_events ae
		          WHERE ae.capability_token_id = ?
		            AND ae.resource_type = 'verification_bundle'
		            AND ae.resource_id = vb.id
		            AND ae.event_type IN ('verify.triggered', 'verification.triggered')
		            AND ae.outcome IN ('allowed', 'succeeded')
		      )
		  )`, tokenID, tokenID, tokenID,
	).Scan(&count)
	if err != nil {
		return 0, mapErr(err)
	}
	return count, nil
}

// CountActiveVerificationsForRepo counts currently in-flight ('pending') verification bundles in repoID.
func (s *Store) CountActiveVerificationsForRepo(ctx context.Context, repoID string) (int, error) {
	var count int
	err := s.r().QueryRowContext(ctx, `
		SELECT COUNT(1)
		FROM verification_bundles
		WHERE repo_id = ? AND status = 'pending'`, repoID,
	).Scan(&count)
	if err != nil {
		return 0, mapErr(err)
	}
	return count, nil
}

// GetLatestPassedVerificationWithAttestation fetches the most recent passed VerificationBundle
// for (changeID, treeSHA) carrying a non-empty cryptographic attestation blob.
func (s *Store) GetLatestPassedVerificationWithAttestation(ctx context.Context, changeID, treeSHA string) (*domain.VerificationBundle, error) {
	row := s.r().QueryRowContext(ctx, `
		SELECT `+verificationBundleColumns+`
		FROM verification_bundles
		WHERE change_id = ?
		  AND tree_sha = ?
		  AND status = 'passed'
		  AND attestation_format != 'none'
		  AND attestation_blob_sha256 IS NOT NULL
		  AND attestation_blob_sha256 != ''
		ORDER BY created_at DESC, id DESC
		LIMIT 1`, changeID, treeSHA,
	)
	return scanVerificationBundle(row)
}
