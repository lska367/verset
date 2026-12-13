package verify

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

const (
	// InTotoStatementTypeV1 is the canonical in-toto Statement v1 _type URI.
	InTotoStatementTypeV1 = "https://in-toto.io/Statement/v1"
	// InTotoDSSEPayloadType is the canonical DSSE payloadType for in-toto statements.
	InTotoDSSEPayloadType = "application/vnd.in-toto+json"
	// SLSAProvenancePredicateV1 is the canonical SLSA Provenance v1 predicateType URI.
	SLSAProvenancePredicateV1 = "https://slsa.dev/provenance/v1"
	// VersetReleasePredicateV1 is the predicateType URI for Verset immutable release attestations.
	VersetReleasePredicateV1 = "https://verset.dev/attestation/release/v1"
)

// DSSEEnvelope is a canonical Dead Simple Signing Envelope (DSSE v1).
type DSSEEnvelope struct {
	PayloadType string          `json:"payloadType"`
	Payload     string          `json:"payload"`
	Signatures  []DSSESignature `json:"signatures"`
}

// DSSESignature holds one cryptographic signature entry inside a DSSEEnvelope.
type DSSESignature struct {
	KeyID string `json:"keyid"`
	Sig   string `json:"sig"`
}

// InTotoSubject identifies a single attested software artifact by name and cryptographic digests.
type InTotoSubject struct {
	Name   string            `json:"name"`
	Digest map[string]string `json:"digest"`
}

// InTotoStatement represents an in-toto Attestation Statement v1.
type InTotoStatement struct {
	Type          string          `json:"_type"`
	Subject       []InTotoSubject `json:"subject"`
	PredicateType string          `json:"predicateType"`
	Predicate     json.RawMessage `json:"predicate"`
}

// AttestationSigner signs and verifies in-toto DSSE v1 envelopes using a persistent Ed25519 keypair.
type AttestationSigner struct {
	privKey ed25519.PrivateKey
	pubKey  ed25519.PublicKey
	keyID   string
	keyPath string
}

// LoadOrCreateAttestationSigner loads an Ed25519 PKCS#8 PEM private key from keyPath,
// or atomically generates and persists a new 0600 key if keyPath does not yet exist.
func LoadOrCreateAttestationSigner(keyPath string) (*AttestationSigner, error) {
	cleaned := strings.TrimSpace(keyPath)
	if cleaned == "" {
		return nil, fmt.Errorf("%w: attestation key path is required", domain.ErrInvalidInput)
	}

	raw, err := os.ReadFile(cleaned)
	if err == nil {
		signer, parseErr := parseAttestationPrivateKeyPEM(raw)
		if parseErr != nil {
			return nil, fmt.Errorf("verify: load attestation key %q: %w", cleaned, parseErr)
		}
		signer.keyPath = cleaned
		return signer, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("verify: read attestation key %q: %w", cleaned, err)
	}

	if err := os.MkdirAll(filepath.Dir(cleaned), 0o750); err != nil {
		return nil, fmt.Errorf("verify: create attestation key directory: %w", err)
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("verify: generate ed25519 attestation key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, fmt.Errorf("verify: marshal ed25519 PKCS8 key: %w", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: der,
	})

	// Create exclusively with 0600 permissions so concurrent startups never clobber an existing key.
	f, openErr := os.OpenFile(cleaned, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if openErr != nil {
		if errors.Is(openErr, os.ErrExist) {
			existingRaw, rErr := os.ReadFile(cleaned)
			if rErr != nil {
				return nil, fmt.Errorf("verify: read concurrently created attestation key %q: %w", cleaned, rErr)
			}
			signer, parseErr := parseAttestationPrivateKeyPEM(existingRaw)
			if parseErr != nil {
				return nil, fmt.Errorf("verify: parse attestation key %q: %w", cleaned, parseErr)
			}
			signer.keyPath = cleaned
			return signer, nil
		}
		return nil, fmt.Errorf("verify: create attestation key %q: %w", cleaned, openErr)
	}
	writeErr := writeAllAndChmod0600(f, cleaned, pemBytes)
	if writeErr != nil {
		_ = os.Remove(cleaned)
		return nil, writeErr
	}

	signer, err := NewAttestationSignerFromKey(priv)
	if err != nil {
		return nil, err
	}
	signer.keyPath = cleaned
	return signer, nil
}

func writeAllAndChmod0600(f *os.File, path string, data []byte) error {
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return fmt.Errorf("verify: chmod 0600 attestation key %q: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("verify: write attestation key %q: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("verify: sync attestation key %q: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("verify: close attestation key %q: %w", path, err)
	}
	return nil
}

// NewAttestationSignerFromKey wraps an existing Ed25519 private key in an AttestationSigner.
func NewAttestationSignerFromKey(priv ed25519.PrivateKey) (*AttestationSigner, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: invalid ed25519 private key size %d", domain.ErrInvalidInput, len(priv))
	}
	privCopy := append(ed25519.PrivateKey(nil), priv...)
	pub := privCopy.Public().(ed25519.PublicKey)
	return &AttestationSigner{
		privKey: privCopy,
		pubKey:  pub,
		keyID:   computeEd25519KeyID(pub),
	}, nil
}

func parseAttestationPrivateKeyPEM(raw []byte) (*AttestationSigner, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, fmt.Errorf("%w: invalid PEM block", domain.ErrAttestationInvalid)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: parse PKCS8 private key: %v", domain.ErrAttestationInvalid, err)
	}
	priv, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%w: PKCS8 key is not Ed25519 (%T)", domain.ErrAttestationInvalid, parsed)
	}
	return NewAttestationSignerFromKey(priv)
}

func computeEd25519KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:16]) // 32-hex-char (128-bit) SHA-256 prefix
}

// KeyID returns the deterministic SHA-256 hex prefix identifying the signer's public key.
func (s *AttestationSigner) KeyID() string {
	if s == nil {
		return ""
	}
	return s.keyID
}

// KeyPath returns the backing PEM file path if loaded from disk.
func (s *AttestationSigner) KeyPath() string {
	if s == nil {
		return ""
	}
	return s.keyPath
}

// PublicKey returns a defensive copy of the signer's Ed25519 public key.
func (s *AttestationSigner) PublicKey() ed25519.PublicKey {
	if s == nil || len(s.pubKey) == 0 {
		return nil
	}
	return append(ed25519.PublicKey(nil), s.pubKey...)
}

// PublicKeyPEM encodes the signer's Ed25519 public key as a PKIX PEM block.
func (s *AttestationSigner) PublicKeyPEM() ([]byte, error) {
	if s == nil || len(s.pubKey) == 0 {
		return nil, fmt.Errorf("%w: nil attestation signer", domain.ErrInvalidInput)
	}
	der, err := x509.MarshalPKIXPublicKey(s.pubKey)
	if err != nil {
		return nil, fmt.Errorf("verify: marshal ed25519 public key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: der,
	}), nil
}

// DSSEPAE computes the canonical DSSE v1 Pre-Authentication Encoding:
// "DSSEv1 <len(payloadType)> <payloadType> <len(payload)> <payload>".
func DSSEPAE(payloadType string, payload []byte) []byte {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "DSSEv1 %d %s %d ", len(payloadType), payloadType, len(payload))
	buf.Write(payload)
	return buf.Bytes()
}

// SignStatement signs an arbitrary in-toto Statement v1 and returns its JSON DSSEEnvelope.
func (s *AttestationSigner) SignStatement(stmt *InTotoStatement) ([]byte, error) {
	if s == nil || len(s.privKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: attestation signer is not initialized", domain.ErrInvalidInput)
	}
	if stmt == nil {
		return nil, fmt.Errorf("%w: nil in-toto statement", domain.ErrInvalidInput)
	}
	if stmt.Type == "" {
		stmt.Type = InTotoStatementTypeV1
	}
	if len(stmt.Subject) == 0 || strings.TrimSpace(stmt.PredicateType) == "" {
		return nil, fmt.Errorf("%w: in-toto statement requires non-empty subject and predicateType", domain.ErrInvalidInput)
	}

	payloadBytes, err := json.Marshal(stmt)
	if err != nil {
		return nil, fmt.Errorf("verify: marshal in-toto statement: %w", err)
	}
	pae := DSSEPAE(InTotoDSSEPayloadType, payloadBytes)
	sig := ed25519.Sign(s.privKey, pae)

	env := DSSEEnvelope{
		PayloadType: InTotoDSSEPayloadType,
		Payload:     base64.StdEncoding.EncodeToString(payloadBytes),
		Signatures: []DSSESignature{
			{
				KeyID: s.keyID,
				Sig:   base64.StdEncoding.EncodeToString(sig),
			},
		},
	}
	return json.Marshal(env)
}

// SignVerificationBundle constructs an in-toto Statement v1 with a SLSA Provenance v1 predicate
// covering builder, runner, exit_code, tests, coverage, diagnostics, artifacts, and timestamps,
// and signs it in a canonical DSSE v1 envelope.
func (s *AttestationSigner) SignVerificationBundle(
	repo *domain.Repository,
	bundle *domain.VerificationBundle,
	changeID string,
	treeSHA string,
) ([]byte, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: nil attestation signer", domain.ErrInvalidInput)
	}
	if bundle == nil {
		return nil, fmt.Errorf("%w: nil verification bundle", domain.ErrInvalidInput)
	}

	effChangeID := strings.TrimSpace(changeID)
	if effChangeID == "" {
		effChangeID = bundle.ChangeID
	}
	effTreeSHA := strings.TrimSpace(treeSHA)
	if effTreeSHA == "" {
		effTreeSHA = bundle.TreeSHA
	}
	if effTreeSHA == "" {
		return nil, fmt.Errorf("%w: tree_sha is required for verification attestation", domain.ErrInvalidInput)
	}

	repoRef := bundle.RepoID
	repoSlug := ""
	if repo != nil {
		if slug := strings.TrimSpace(repo.Slug()); slug != "" && slug != "/" {
			repoSlug = slug
			repoRef = slug
		}
	}

	primaryDigest := map[string]string{
		"gitTree": effTreeSHA,
	}
	if isHexOfLen(effTreeSHA, 40) {
		primaryDigest["sha1"] = strings.ToLower(effTreeSHA)
	} else if isHexOfLen(effTreeSHA, 64) {
		primaryDigest["sha256"] = strings.ToLower(effTreeSHA)
	}
	if strings.TrimSpace(bundle.CommitSHA) != "" {
		primaryDigest["gitCommit"] = strings.TrimSpace(bundle.CommitSHA)
	}

	subjects := []InTotoSubject{
		{
			Name:   fmt.Sprintf("verset://%s/changes/%s", repoRef, effChangeID),
			Digest: primaryDigest,
		},
	}

	var byproducts []map[string]any
	for _, art := range bundle.Artifacts {
		if strings.TrimSpace(art.BlobSHA256) == "" {
			continue
		}
		uri := art.URI
		if uri == "" {
			uri = "verset://blobs/sha256/" + art.BlobSHA256
		}
		byproducts = append(byproducts, map[string]any{
			"name":      art.Kind,
			"uri":       uri,
			"mediaType": art.MimeType,
			"digest": map[string]string{
				"sha256": strings.ToLower(art.BlobSHA256),
			},
		})
	}

	var coverageSummary map[string]any
	if bundle.CoverageReport != nil {
		coverageSummary = map[string]any{
			"format":        bundle.CoverageReport.Format,
			"total_lines":   bundle.CoverageReport.TotalLines,
			"covered_lines": bundle.CoverageReport.CoveredLines,
			"line_rate_pct": bundle.CoverageReport.LineRatePct,
			"delta_pct":     bundle.CoverageReport.DeltaPct,
		}
	} else if bundle.CoverageDeltaPct != nil {
		coverageSummary = map[string]any{
			"delta_pct": *bundle.CoverageDeltaPct,
		}
	}

	predicateObj := map[string]any{
		"buildDefinition": map[string]any{
			"buildType": "https://verset.dev/verify/v1",
			"externalParameters": map[string]any{
				"repo_id":            bundle.RepoID,
				"repository":         repoSlug,
				"stack_id":           bundle.StackID,
				"change_id":          effChangeID,
				"change_revision_id": bundle.ChangeRevisionID,
				"commit_sha":         bundle.CommitSHA,
				"tree_sha":           effTreeSHA,
				"runner_kind":        bundle.RunnerKind,
				"network_policy":     bundle.NetworkPolicy,
				"command":            bundle.Command,
				"environment_digest": bundle.EnvironmentDigest,
			},
			"internalParameters": map[string]any{
				"bundle_id":         bundle.ID,
				"status":            bundle.Status,
				"exit_code":         bundle.ExitCode,
				"duration_ms":       bundle.DurationMS,
				"dagger_cache_hit":  bundle.DaggerCacheHit,
				"tests": map[string]int{
					"total":   bundle.TestsTotal,
					"passed":  bundle.TestsPassed,
					"failed":  bundle.TestsFailed,
					"skipped": bundle.TestsSkipped,
				},
				"coverage":          coverageSummary,
				"diagnostics_count": len(bundle.Diagnostics),
				"flaky_tests":       bundle.FlakyTests,
			},
		},
		"runDetails": map[string]any{
			"builder": map[string]any{
				"id": "https://verset.dev/builders/" + string(bundle.RunnerKind),
			},
			"metadata": map[string]any{
				"invocationId": bundle.ID,
				"startedOn":    bundle.StartedAt,
				"finishedOn":   bundle.FinishedAt,
				"createdAt":    bundle.CreatedAt,
				"updatedAt":    bundle.UpdatedAt,
			},
			"byproducts": byproducts,
		},
	}

	predRaw, err := json.Marshal(predicateObj)
	if err != nil {
		return nil, fmt.Errorf("verify: marshal slsa provenance predicate: %w", err)
	}

	stmt := &InTotoStatement{
		Type:          InTotoStatementTypeV1,
		Subject:       subjects,
		PredicateType: SLSAProvenancePredicateV1,
		Predicate:     predRaw,
	}
	return s.SignStatement(stmt)
}

// SignRelease constructs an in-toto Statement v1 binding a Release (tag, target commitish)
// and all of its release asset SHA-256 digests, signed in a canonical DSSE v1 envelope.
func (s *AttestationSigner) SignRelease(
	repo *domain.Repository,
	release *domain.Release,
	assets []domain.ReleaseAsset,
) ([]byte, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: nil attestation signer", domain.ErrInvalidInput)
	}
	if release == nil || strings.TrimSpace(release.TagName) == "" {
		return nil, fmt.Errorf("%w: release with non-empty tag_name is required", domain.ErrInvalidInput)
	}

	repoRef := release.RepoID
	repoSlug := ""
	if repo != nil {
		if slug := strings.TrimSpace(repo.Slug()); slug != "" && slug != "/" {
			repoSlug = slug
			repoRef = slug
		}
	}

	releaseDigest := map[string]string{}
	commitish := strings.TrimSpace(release.TargetCommitish)
	if commitish != "" {
		releaseDigest["gitCommit"] = commitish
		if isHexOfLen(commitish, 40) {
			releaseDigest["sha1"] = strings.ToLower(commitish)
		} else if isHexOfLen(commitish, 64) {
			releaseDigest["sha256"] = strings.ToLower(commitish)
		}
	} else {
		tagSum := sha256.Sum256([]byte(repoRef + "@" + release.TagName))
		releaseDigest["sha256"] = hex.EncodeToString(tagSum[:])
	}

	subjects := []InTotoSubject{
		{
			Name:   fmt.Sprintf("verset://%s/releases/%s", repoRef, release.TagName),
			Digest: releaseDigest,
		},
	}

	sortedAssets := append([]domain.ReleaseAsset(nil), assets...)
	sort.Slice(sortedAssets, func(i, j int) bool {
		if sortedAssets[i].Name != sortedAssets[j].Name {
			return sortedAssets[i].Name < sortedAssets[j].Name
		}
		return sortedAssets[i].AssetID < sortedAssets[j].AssetID
	})

	assetMeta := make([]map[string]any, 0, len(sortedAssets))
	for _, a := range sortedAssets {
		sha := strings.ToLower(strings.TrimSpace(a.BlobSHA256))
		if sha != "" {
			subjects = append(subjects, InTotoSubject{
				Name: a.Name,
				Digest: map[string]string{
					"sha256": sha,
				},
			})
		}
		assetMeta = append(assetMeta, map[string]any{
			"asset_id":     a.AssetID,
			"name":         a.Name,
			"content_type": a.ContentType,
			"size_bytes":   a.SizeBytes,
			"blob_sha256":  sha,
		})
	}

	predicateObj := map[string]any{
		"release_id":         release.ReleaseID,
		"repo_id":            release.RepoID,
		"repository":         repoSlug,
		"tag_name":           release.TagName,
		"target_commitish":   release.TargetCommitish,
		"name":               release.Name,
		"is_draft":           release.IsDraft,
		"is_prerelease":      release.IsPrerelease,
		"is_immutable":       release.IsImmutable,
		"created_by_user_id": release.CreatedByUserID,
		"published_at":       release.PublishedAt,
		"created_at":         release.CreatedAt,
		"assets":             assetMeta,
	}
	predRaw, err := json.Marshal(predicateObj)
	if err != nil {
		return nil, fmt.Errorf("verify: marshal release predicate: %w", err)
	}

	stmt := &InTotoStatement{
		Type:          InTotoStatementTypeV1,
		Subject:       subjects,
		PredicateType: VersetReleasePredicateV1,
		Predicate:     predRaw,
	}
	return s.SignStatement(stmt)
}

// VerifyDSSE verifies a DSSE v1 Ed25519 envelope using this signer's public key
// and decodes the embedded in-toto Statement v1.
func (s *AttestationSigner) VerifyDSSE(envelopeJSON []byte) (*InTotoStatement, error) {
	if s == nil || len(s.pubKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: attestation verifier has no valid public key", domain.ErrAttestationInvalid)
	}
	return VerifyDSSEWithPublicKey(s.pubKey, envelopeJSON)
}

// VerifyDSSEWithPublicKey verifies a DSSE v1 Ed25519 envelope against pubKey and decodes its in-toto Statement v1.
func VerifyDSSEWithPublicKey(pubKey ed25519.PublicKey, envelopeJSON []byte) (*InTotoStatement, error) {
	if len(pubKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: invalid Ed25519 public key size", domain.ErrAttestationInvalid)
	}
	if len(bytes.TrimSpace(envelopeJSON)) == 0 {
		return nil, fmt.Errorf("%w: empty DSSE envelope", domain.ErrAttestationInvalid)
	}

	var env DSSEEnvelope
	if err := json.Unmarshal(envelopeJSON, &env); err != nil {
		return nil, fmt.Errorf("%w: decode DSSE envelope: %v", domain.ErrAttestationInvalid, err)
	}
	if env.PayloadType != InTotoDSSEPayloadType {
		return nil, fmt.Errorf("%w: unexpected DSSE payloadType %q", domain.ErrAttestationInvalid, env.PayloadType)
	}
	if strings.TrimSpace(env.Payload) == "" {
		return nil, fmt.Errorf("%w: DSSE envelope missing payload", domain.ErrAttestationInvalid)
	}
	if len(env.Signatures) == 0 {
		return nil, fmt.Errorf("%w: DSSE envelope has no signatures", domain.ErrAttestationInvalid)
	}

	payloadBytes, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return nil, fmt.Errorf("%w: decode DSSE base64 payload: %v", domain.ErrAttestationInvalid, err)
	}

	expectedKeyID := computeEd25519KeyID(pubKey)
	pae := DSSEPAE(env.PayloadType, payloadBytes)

	verified := false
	for _, sigEntry := range env.Signatures {
		if sigEntry.KeyID != "" && sigEntry.KeyID != expectedKeyID {
			continue
		}
		sigBytes, dErr := base64.StdEncoding.DecodeString(sigEntry.Sig)
		if dErr != nil || len(sigBytes) != ed25519.SignatureSize {
			continue
		}
		if ed25519.Verify(pubKey, pae, sigBytes) {
			verified = true
			break
		}
	}
	if !verified {
		return nil, fmt.Errorf("%w: Ed25519 DSSE signature verification failed", domain.ErrAttestationInvalid)
	}

	var stmt InTotoStatement
	if err := json.Unmarshal(payloadBytes, &stmt); err != nil {
		return nil, fmt.Errorf("%w: decode in-toto statement: %v", domain.ErrAttestationInvalid, err)
	}
	if stmt.Type != InTotoStatementTypeV1 {
		return nil, fmt.Errorf("%w: unsupported in-toto statement _type %q", domain.ErrAttestationInvalid, stmt.Type)
	}
	if len(stmt.Subject) == 0 || strings.TrimSpace(stmt.PredicateType) == "" {
		return nil, fmt.Errorf("%w: in-toto statement missing subject or predicateType", domain.ErrAttestationInvalid)
	}
	return &stmt, nil
}

func isHexOfLen(s string, want int) bool {
	if len(s) != want {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
