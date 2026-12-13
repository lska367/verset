package mirror_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
	"github.com/lska367/verset/internal/vcs/mirror"
)

// serveGitSmartHTTP serves git-upload-pack and git-receive-pack for upstreamBare under /<owner>/<repo>.git/*.
func serveGitSmartHTTP(w http.ResponseWriter, r *http.Request, upstreamBare string) bool {
	if strings.HasSuffix(r.URL.Path, "/info/refs") {
		svc := r.URL.Query().Get("service")
		if svc != "git-upload-pack" && svc != "git-receive-pack" {
			http.Error(w, "unsupported service", http.StatusForbidden)
			return true
		}
		sub := strings.TrimPrefix(svc, "git-")
		w.Header().Set("Content-Type", "application/x-"+svc+"-advertisement")
		cmd := exec.CommandContext(r.Context(), "git", sub, "--stateless-rpc", "--advertise-refs", upstreamBare)
		out, err := cmd.Output()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return true
		}
		pkt := "# service=" + svc + "\n"
		prefix := bytes.NewBuffer(nil)
		_, _ = io.WriteString(prefix, formatPktLine(pkt)+"0000")
		_, _ = w.Write(prefix.Bytes())
		_, _ = w.Write(out)
		return true
	}

	var svc string
	if strings.HasSuffix(r.URL.Path, "/git-upload-pack") {
		svc = "upload-pack"
	} else if strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
		svc = "receive-pack"
	} else {
		return false
	}

	var body io.Reader = r.Body
	if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return true
		}
		defer gz.Close()
		body = gz
	}
	w.Header().Set("Content-Type", "application/x-git-"+svc+"-result")
	cmd := exec.CommandContext(r.Context(), "git", svc, "--stateless-rpc", upstreamBare)
	cmd.Stdin = body
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	if err := cmd.Run(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return true
	}
	_, _ = w.Write(outBuf.Bytes())
	return true
}

func formatPktLine(s string) string {
	const hexDigits = "0123456789abcdef"
	n := len(s) + 4
	return string([]byte{
		hexDigits[(n>>12)&0xf],
		hexDigits[(n>>8)&0xf],
		hexDigits[(n>>4)&0xf],
		hexDigits[n&0xf],
	}) + s
}

func (h *mirrorHarness) createLocalStack(repoID, title, filePath, content string) (*domain.ChangeStack, []domain.Change) {
	h.t.Helper()
	intent, claims := h.createApprovedIntentAndClaims(repoID)
	patchRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          repoID,
		IntentID:        &intent.ID,
		Title:           title,
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: filePath, Content: content}},
		Claims:          claims,
		OperatorID:      h.user.ID,
		AgentIdentityID: &h.agent.ID,
	})
	if err != nil {
		h.t.Fatalf("ApplyPatch: %v", err)
	}
	stack, err := h.store.GetStackByID(h.ctx, patchRes.StackID)
	if err != nil {
		h.t.Fatalf("GetStackByID: %v", err)
	}
	changes, err := h.store.ListChangesByStack(h.ctx, stack.ID)
	if err != nil {
		h.t.Fatalf("ListChangesByStack: %v", err)
	}
	return stack, changes
}

func TestBidirectionalMirror_PullOnlyDefaultStrictlyEnforced(t *testing.T) {
	h := newMirrorHarness(t, 5*time.Minute)
	upstreamBare, _, _ := setupUpstreamBareRepo(t)

	// Default cfg.MirrorPushEnabled is false (ADR-001).
	if h.cfg.MirrorPushEnabled {
		t.Fatalf("expected cfg.MirrorPushEnabled default=false")
	}

	repo := h.createRepo("pull-only", true, &upstreamBare, domain.MirrorAuthNone, nil, 0)
	repo.MirrorBidirectional = true
	if err := h.store.UpdateRepository(h.ctx, repo); err != nil {
		t.Fatal(err)
	}

	syncer := mirror.NewSyncer(h.cfg, h.store, h.engine)
	if _, err := syncer.SyncRepo(h.ctx, repo.ID); err != nil {
		t.Fatalf("initial pull sync: %v", err)
	}
	stack, changes := h.createLocalStack(repo.ID, "Local stack", "src/a.go", "package src\n")

	// 1. Global flag disabled -> both PushTrunk and SyncStackToUpstream MUST fail with ErrMirrorPushDisabled.
	if err := syncer.PushTrunk(h.ctx, repo); !errors.Is(err, mirror.ErrMirrorPushDisabled) {
		t.Fatalf("PushTrunk with global disabled = %v, want ErrMirrorPushDisabled", err)
	}
	if _, err := syncer.SyncStackToUpstream(h.ctx, repo, stack, changes, nil); !errors.Is(err, mirror.ErrMirrorPushDisabled) {
		t.Fatalf("SyncStackToUpstream with global disabled = %v, want ErrMirrorPushDisabled", err)
	}

	// 2. Global flag enabled, repo.MirrorBidirectional=false -> MUST still fail with ErrMirrorPushDisabled.
	h.cfg.MirrorPushEnabled = true
	repo.MirrorBidirectional = false
	if err := syncer.PushTrunk(h.ctx, repo); !errors.Is(err, mirror.ErrMirrorPushDisabled) {
		t.Fatalf("PushTrunk with repo bidirectional=false = %v, want ErrMirrorPushDisabled", err)
	}
	if _, err := syncer.SyncStackToUpstream(h.ctx, repo, stack, changes, nil); !errors.Is(err, mirror.ErrMirrorPushDisabled) {
		t.Fatalf("SyncStackToUpstream with repo bidirectional=false = %v, want ErrMirrorPushDisabled", err)
	}
}

func TestBidirectionalMirror_PushTrunkWithIsolatedCredentials(t *testing.T) {
	h := newMirrorHarness(t, 5*time.Minute)
	h.cfg.MirrorPushEnabled = true
	upstreamBare, _, _ := setupUpstreamBareRepo(t)

	const secretToken = "ghp_mirror_trunk_secret_1234567890"
	var sawPushAuth bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "x-access-token" || pass != secretToken {
			w.Header().Set("WWW-Authenticate", `Basic realm="Upstream"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
			sawPushAuth = true
		}
		if !serveGitSmartHTTP(w, r, upstreamBare) {
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	httpURL := srv.URL + "/acme/demo.git"
	envName := "VERSET_TEST_TRUNK_TOKEN"
	repo := h.createRepo("trunk-push", true, &httpURL, domain.MirrorAuthHTTPSTokenEnv, &envName, 0)
	repo.MirrorBidirectional = true
	if err := h.store.UpdateRepository(h.ctx, repo); err != nil {
		t.Fatal(err)
	}

	syncer := mirror.NewSyncer(h.cfg, h.store, h.engine, mirror.WithGetenvFunc(func(k string) string {
		if k == envName {
			return secretToken
		}
		return ""
	}))

	if _, err := syncer.SyncRepo(h.ctx, repo.ID); err != nil {
		t.Fatalf("initial sync: %v", err)
	}

	// Merge a local change onto Verset main so local main is ahead of upstream.
	stack, changes := h.createLocalStack(repo.ID, "Trunk commit", "src/trunk.go", "package src\nfunc Trunk() {}\n")
	ch := changes[0]
	now := domain.NowUTC()
	if err := h.store.SubmitReviewDecision(h.ctx, &domain.ReviewDecision{
		ID:               domain.MustNewID(),
		RepoID:           repo.ID,
		ChangeID:         ch.ID,
		ChangeRevisionID: *ch.CurrentRevisionID,
		ReviewerUserID:   h.user.ID,
		Decision:         domain.ReviewDecisionApproved,
		ApprovedTreeSHA:  ch.CurrentTreeSHA,
		Body:             "lgtm",
		CreatedAt:        now,
		UpdatedAt:        now,
	}, domain.ReviewApproved); err != nil {
		t.Fatal(err)
	}
	if err := h.store.CreateVerificationBundle(h.ctx, &domain.VerificationBundle{
		ID:                domain.MustNewID(),
		RepoID:            repo.ID,
		StackID:           stack.ID,
		ChangeID:          ch.ID,
		ChangeRevisionID:  *ch.CurrentRevisionID,
		CommitSHA:         ch.CurrentCommitSHA,
		TreeSHA:           ch.CurrentTreeSHA,
		RunnerKind:        domain.RunnerRootlessContainer,
		Status:            domain.VerificationPassed,
		EnvironmentDigest: "oci://local",
		NetworkPolicy:     domain.NetworkPolicyNone,
		Command:           []string{"true"},
		FlakyTests:        []string{},
		SASTSummaryJSON:   "{}",
		Artifacts:         []domain.VerificationArtifact{},
		AttestationFormat: domain.AttestationNone,
		CreatedAt:         now,
		UpdatedAt:         now,
	}); err != nil {
		t.Fatal(err)
	}
	mergeRes, err := h.engine.MergeStack(h.ctx, jjengine.MergeStackRequest{
		RepoID:         repo.ID,
		StackID:        stack.ID,
		MergedByUserID: h.user.ID,
	})
	if err != nil {
		t.Fatalf("MergeStack: %v", err)
	}

	if err := syncer.PushTrunk(h.ctx, repo); err != nil {
		t.Fatalf("PushTrunk: %v", err)
	}
	if !sawPushAuth {
		t.Fatalf("expected authenticated git-receive-pack call on upstream")
	}

	upstreamMain := runGit(t, upstreamBare, "rev-parse", "refs/heads/main")
	if upstreamMain != mergeRes.MergeCommitSHA {
		t.Fatalf("upstream main = %s, want %s", upstreamMain, mergeRes.MergeCommitSHA)
	}
}

func TestSyncStackToUpstream_GitHubGiteaGitLabWriteback(t *testing.T) {
	providers := []struct {
		name           string
		provider       string
		expectedHeader string
		expectedPrefix string
		apiPathPrefix  string
	}{
		{
			name:           "GitHub",
			provider:       "github",
			expectedHeader: "Authorization",
			expectedPrefix: "Bearer ",
			apiPathPrefix:  "/api-gh",
		},
		{
			name:           "Forgejo/Gitea",
			provider:       "forgejo",
			expectedHeader: "Authorization",
			expectedPrefix: "token ",
			apiPathPrefix:  "/api-gitea/api/v1",
		},
		{
			name:           "GitLab",
			provider:       "gitlab",
			expectedHeader: "PRIVATE-TOKEN",
			expectedPrefix: "",
			apiPathPrefix:  "/api-gl/api/v4",
		},
	}

	for _, tc := range providers {
		t.Run(tc.name, func(t *testing.T) {
			h := newMirrorHarness(t, 5*time.Minute)
			h.cfg.MirrorPushEnabled = true
			upstreamBare, _, _ := setupUpstreamBareRepo(t)
			const apiToken = "upstream_provider_secret_token_xyz"

			var (
				mu             sync.Mutex
				createdCount   int
				updatedCount   int
				statusPosts    int
				lastStatusBody map[string]any
				storedPRNum    int
				storedBranch   string
				storedTitle    string
			)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// Git Smart HTTP endpoints under /acme/demo.git/*
				if strings.HasPrefix(r.URL.Path, "/acme/demo.git/") {
					user, pass, ok := r.BasicAuth()
					if !ok || user != "x-access-token" || pass != apiToken {
						w.Header().Set("WWW-Authenticate", `Basic realm="Git"`)
						http.Error(w, "unauthorized", http.StatusUnauthorized)
						return
					}
					serveGitSmartHTTP(w, r, upstreamBare)
					return
				}

				// Provider REST API endpoints.
				authVal := r.Header.Get(tc.expectedHeader)
				if authVal != tc.expectedPrefix+apiToken {
					http.Error(w, "bad provider auth: "+authVal, http.StatusUnauthorized)
					return
				}

				mu.Lock()
				defer mu.Unlock()
				escapedPath := r.URL.EscapedPath()

				switch tc.provider {
				case "github":
					switch {
					case r.Method == http.MethodGet && escapedPath == "/api-gh/repos/acme/demo/pulls":
						if storedPRNum == 0 {
							_ = json.NewEncoder(w).Encode([]any{})
						} else {
							_ = json.NewEncoder(w).Encode([]map[string]any{{
								"number":   storedPRNum,
								"html_url": "https://github.com/acme/demo/pull/42",
							}})
						}
					case r.Method == http.MethodPost && escapedPath == "/api-gh/repos/acme/demo/pulls":
						var body map[string]any
						_ = json.NewDecoder(r.Body).Decode(&body)
						createdCount++
						storedPRNum = 42
						storedBranch, _ = body["head"].(string)
						storedTitle, _ = body["title"].(string)
						w.WriteHeader(http.StatusCreated)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"number":   storedPRNum,
							"html_url": "https://github.com/acme/demo/pull/42",
						})
					case r.Method == http.MethodPatch && escapedPath == "/api-gh/repos/acme/demo/pulls/42":
						var body map[string]any
						_ = json.NewDecoder(r.Body).Decode(&body)
						updatedCount++
						storedTitle, _ = body["title"].(string)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"number":   storedPRNum,
							"html_url": "https://github.com/acme/demo/pull/42",
						})
					case r.Method == http.MethodPost && strings.HasPrefix(escapedPath, "/api-gh/repos/acme/demo/statuses/"):
						statusPosts++
						lastStatusBody = map[string]any{}
						_ = json.NewDecoder(r.Body).Decode(&lastStatusBody)
						w.WriteHeader(http.StatusCreated)
						_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
					default:
						http.NotFound(w, r)
					}

				case "forgejo":
					switch {
					case r.Method == http.MethodGet && escapedPath == "/api-gitea/api/v1/repos/acme/demo/pulls":
						if storedPRNum == 0 {
							_ = json.NewEncoder(w).Encode([]any{})
						} else {
							_ = json.NewEncoder(w).Encode([]map[string]any{{
								"number":   storedPRNum,
								"html_url": "https://forgejo.example/acme/demo/pulls/7",
								"head":     map[string]any{"ref": storedBranch},
							}})
						}
					case r.Method == http.MethodPost && escapedPath == "/api-gitea/api/v1/repos/acme/demo/pulls":
						var body map[string]any
						_ = json.NewDecoder(r.Body).Decode(&body)
						createdCount++
						storedPRNum = 7
						storedBranch, _ = body["head"].(string)
						storedTitle, _ = body["title"].(string)
						w.WriteHeader(http.StatusCreated)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"number":   storedPRNum,
							"html_url": "https://forgejo.example/acme/demo/pulls/7",
						})
					case r.Method == http.MethodPatch && escapedPath == "/api-gitea/api/v1/repos/acme/demo/pulls/7":
						var body map[string]any
						_ = json.NewDecoder(r.Body).Decode(&body)
						updatedCount++
						storedTitle, _ = body["title"].(string)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"number":   storedPRNum,
							"html_url": "https://forgejo.example/acme/demo/pulls/7",
						})
					case r.Method == http.MethodPost && strings.HasPrefix(escapedPath, "/api-gitea/api/v1/repos/acme/demo/statuses/"):
						statusPosts++
						lastStatusBody = map[string]any{}
						_ = json.NewDecoder(r.Body).Decode(&lastStatusBody)
						w.WriteHeader(http.StatusCreated)
						_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
					default:
						http.NotFound(w, r)
					}

				case "gitlab":
					switch {
					case r.Method == http.MethodGet && escapedPath == "/api-gl/api/v4/projects/acme%2Fdemo/merge_requests":
						if storedPRNum == 0 {
							_ = json.NewEncoder(w).Encode([]any{})
						} else {
							_ = json.NewEncoder(w).Encode([]map[string]any{{
								"iid":     storedPRNum,
								"web_url": "https://gitlab.example/acme/demo/-/merge_requests/15",
							}})
						}
					case r.Method == http.MethodPost && escapedPath == "/api-gl/api/v4/projects/acme%2Fdemo/merge_requests":
						var body map[string]any
						_ = json.NewDecoder(r.Body).Decode(&body)
						createdCount++
						storedPRNum = 15
						storedBranch, _ = body["source_branch"].(string)
						storedTitle, _ = body["title"].(string)
						w.WriteHeader(http.StatusCreated)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"iid":     storedPRNum,
							"web_url": "https://gitlab.example/acme/demo/-/merge_requests/15",
						})
					case r.Method == http.MethodPut && escapedPath == "/api-gl/api/v4/projects/acme%2Fdemo/merge_requests/15":
						var body map[string]any
						_ = json.NewDecoder(r.Body).Decode(&body)
						updatedCount++
						storedTitle, _ = body["title"].(string)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"iid":     storedPRNum,
							"web_url": "https://gitlab.example/acme/demo/-/merge_requests/15",
						})
					case r.Method == http.MethodPost && strings.HasPrefix(escapedPath, "/api-gl/api/v4/projects/acme%2Fdemo/statuses/"):
						statusPosts++
						lastStatusBody = map[string]any{}
						_ = json.NewDecoder(r.Body).Decode(&lastStatusBody)
						w.WriteHeader(http.StatusCreated)
						_ = json.NewEncoder(w).Encode(map[string]any{"id": 1})
					default:
						http.NotFound(w, r)
					}
				}
			}))
			defer srv.Close()

			httpURL := srv.URL + "/acme/demo.git"
			envName := "VERSET_TEST_PROVIDER_TOKEN"
			repo := h.createRepo("wb-"+tc.provider, true, &httpURL, domain.MirrorAuthHTTPSTokenEnv, &envName, 0)
			repo.MirrorBidirectional = true
			repo.MirrorProvider = tc.provider
			repo.MirrorRemoteAPIBase = srv.URL + tc.apiPathPrefix
			if err := h.store.UpdateRepository(h.ctx, repo); err != nil {
				t.Fatal(err)
			}

			syncer := mirror.NewSyncer(h.cfg, h.store, h.engine, mirror.WithGetenvFunc(func(k string) string {
				if k == envName {
					return apiToken
				}
				return ""
			}))

			if _, err := syncer.SyncRepo(h.ctx, repo.ID); err != nil {
				t.Fatalf("initial sync: %v", err)
			}
			stack, changes := h.createLocalStack(repo.ID, "feat: add mirror writeback", "src/wb.go", "package src\n")

			// First SyncStackToUpstream -> creates PR/MR + posts Commit Status.
			res1, err := syncer.SyncStackToUpstream(h.ctx, repo, stack, changes, &mirror.UpstreamSyncSummary{
				Body:              "Automated stack writeback",
				CommitStatus:      "success",
				StatusContext:     "verset/verify",
				StatusDescription: "All 12 tests passed",
				TargetURL:         "https://verset.local/runs/1",
			})
			if err != nil {
				t.Fatalf("SyncStackToUpstream create (%s): %v", tc.provider, err)
			}
			wantBranch := "verset/stack/" + stack.ID
			if res1.Action != "created" || res1.BranchName != wantBranch || res1.PRNumber == 0 || res1.PRURL == "" || !res1.CommitStatusPosted {
				t.Fatalf("unexpected create result (%s): %+v", tc.provider, res1)
			}

			// Verify upstream bare repo received the stack branch ref!
			upstreamBranchSHA := runGit(t, upstreamBare, "rev-parse", "refs/heads/"+wantBranch)
			if upstreamBranchSHA != res1.HeadCommitSHA {
				t.Fatalf("upstream %s SHA = %s, want %s", wantBranch, upstreamBranchSHA, res1.HeadCommitSHA)
			}

			// Second SyncStackToUpstream -> updates existing PR/MR idempotently and posts failure status.
			res2, err := syncer.SyncStackToUpstream(h.ctx, repo, stack, changes, &mirror.UpstreamSyncSummary{
				Title:             "feat: updated title",
				CommitStatus:      "failure",
				StatusDescription: "1 test failed",
			})
			if err != nil {
				t.Fatalf("SyncStackToUpstream update (%s): %v", tc.provider, err)
			}
			if res2.Action != "updated" || res2.PRNumber != res1.PRNumber || !res2.CommitStatusPosted {
				t.Fatalf("unexpected update result (%s): %+v", tc.provider, res2)
			}

			mu.Lock()
			if createdCount != 1 || updatedCount != 1 || statusPosts != 2 || storedTitle != "feat: updated title" {
				t.Fatalf("unexpected provider call counts (%s): created=%d updated=%d status=%d title=%q",
					tc.provider, createdCount, updatedCount, statusPosts, storedTitle)
			}
			if tc.provider == "gitlab" {
				if lastStatusBody["state"] != "failed" {
					t.Fatalf("expected GitLab status state='failed', got %v", lastStatusBody["state"])
				}
			} else {
				if lastStatusBody["state"] != "failure" {
					t.Fatalf("expected %s status state='failure', got %v", tc.provider, lastStatusBody["state"])
				}
			}
			mu.Unlock()
		})
	}
}
