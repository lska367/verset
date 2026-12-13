package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/store/sqlite"
)

func runUser(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUserUsage(stdout)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printUserUsage(stdout)
		return nil
	case "create":
		return runUserCreate(ctx, args[1:], stdout, stderr)
	case "list":
		return runUserList(ctx, args[1:], stdout, stderr)
	case "set-password":
		return runUserSetPassword(ctx, args[1:], stdout, stderr)
	case "delete":
		return runUserDelete(ctx, args[1:], stdout, stderr)
	default:
		printUserUsage(stderr)
		return fmt.Errorf("unknown user subcommand %q", args[0])
	}
}

func printUserUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  verset user create --username <u> [--display-name <name>] [--email <e>] [--role admin|member|viewer] [--password <pw>|--password-env <ENV>] [--json]
  verset user list [--limit <n>] [--json]
  verset user set-password --username <u> (--password <pw>|--password-env <ENV>) [--json]
  verset user delete --username <u> [--json]
`)
}

type userCLIView struct {
	ID          string          `json:"id"`
	Username    string          `json:"username"`
	DisplayName string          `json:"display_name"`
	Email       string          `json:"email"`
	Role        domain.UserRole `json:"role"`
	IsActive    bool            `json:"is_active"`
	HasPassword bool            `json:"has_password"`
	SSHKeyCount int             `json:"ssh_key_count"`
	CreatedAt   string          `json:"created_at"`
	UpdatedAt   string          `json:"updated_at"`
}

func toUserCLIView(u *domain.User) userCLIView {
	keys := parseStoredSSHKeys(u.SSHPublicKeysJSON)
	return userCLIView{
		ID:          u.ID,
		Username:    u.Username,
		DisplayName: u.DisplayName,
		Email:       u.Email,
		Role:        u.Role,
		IsActive:    u.IsActive,
		HasPassword: u.PasswordHash != nil && strings.TrimSpace(*u.PasswordHash) != "",
		SSHKeyCount: len(keys),
		CreatedAt:   u.CreatedAt,
		UpdatedAt:   u.UpdatedAt,
	}
}

func resolvePasswordFlags(fs *flag.FlagSet, password, passwordEnv string, required bool) (*string, error) {
	hasPW := flagWasSet(fs, "password")
	hasEnv := flagWasSet(fs, "password-env")
	if hasPW && hasEnv {
		return nil, fmt.Errorf("%w: --password and --password-env are mutually exclusive", domain.ErrInvalidInput)
	}
	if !hasPW && !hasEnv {
		if required {
			return nil, fmt.Errorf("%w: either --password or --password-env is required", domain.ErrInvalidInput)
		}
		return nil, nil
	}

	var plain string
	if hasEnv {
		envKey := strings.TrimSpace(passwordEnv)
		if envKey == "" {
			return nil, fmt.Errorf("%w: --password-env must not be empty", domain.ErrInvalidInput)
		}
		var ok bool
		plain, ok = os.LookupEnv(envKey)
		if !ok || plain == "" {
			return nil, fmt.Errorf("%w: environment variable %q is unset or empty", domain.ErrInvalidInput, envKey)
		}
	} else {
		plain = password
	}

	hash, err := auth.HashPassword(plain)
	if err != nil {
		return nil, err
	}
	return &hash, nil
}

func runUserCreate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("user create", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		username    = fs.String("username", "", "Unique username slug (required)")
		displayName = fs.String("display-name", "", "Human display name (defaults to username)")
		email       = fs.String("email", "", "Email address (defaults to <username>@verset.local)")
		roleStr     = fs.String("role", string(domain.UserRoleMember), "User role: admin, member, or viewer")
		password    = fs.String("password", "", "Optional plaintext password (hashed with bcrypt)")
		passwordEnv = fs.String("password-env", "", "Optional environment variable containing password")
		jsonOut     = fs.Bool("json", false, "Emit structured JSON output")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	uname := strings.TrimSpace(*username)
	if uname == "" {
		return fmt.Errorf("%w: --username is required", domain.ErrInvalidInput)
	}
	dname := strings.TrimSpace(*displayName)
	if dname == "" {
		dname = uname
	}
	mail := strings.TrimSpace(*email)
	if mail == "" {
		mail = uname + "@verset.local"
	}
	role := domain.UserRole(strings.TrimSpace(*roleStr))
	if !role.Valid() {
		return fmt.Errorf("%w: invalid --role %q (expected admin, member, or viewer)", domain.ErrInvalidInput, *roleStr)
	}

	passwordHash, err := resolvePasswordFlags(fs, *password, *passwordEnv, false)
	if err != nil {
		return err
	}

	_, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	now := domain.NowUTC()
	u := &domain.User{
		ID:                domain.MustNewID(),
		Username:          uname,
		Email:             mail,
		DisplayName:       dname,
		PasswordHash:      passwordHash,
		Role:              role,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := store.CreateUser(ctx, u); err != nil {
		return err
	}

	view := toUserCLIView(u)
	if *jsonOut {
		return json.NewEncoder(stdout).Encode(view)
	}

	fmt.Fprintf(stdout, "id:           %s\n", view.ID)
	fmt.Fprintf(stdout, "username:     %s\n", view.Username)
	fmt.Fprintf(stdout, "display_name: %s\n", view.DisplayName)
	fmt.Fprintf(stdout, "email:        %s\n", view.Email)
	fmt.Fprintf(stdout, "role:         %s\n", view.Role)
	fmt.Fprintf(stdout, "has_password: %t\n", view.HasPassword)
	return nil
}

func runUserList(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("user list", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		limit   = fs.Int("limit", 100, "Maximum number of users to list")
		jsonOut = fs.Bool("json", false, "Emit structured JSON output")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if *limit <= 0 {
		return fmt.Errorf("%w: --limit must be > 0", domain.ErrInvalidInput)
	}

	_, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	var views []userCLIView
	cursor := ""
	remaining := *limit
	for remaining > 0 {
		pageSize := remaining
		if pageSize > 100 {
			pageSize = 100
		}
		items, next, err := store.ListUsers(ctx, cursor, pageSize)
		if err != nil {
			return err
		}
		for i := range items {
			views = append(views, toUserCLIView(&items[i]))
			remaining--
			if remaining == 0 {
				break
			}
		}
		if next == "" || len(items) == 0 {
			break
		}
		cursor = next
	}
	if views == nil {
		views = []userCLIView{}
	}

	if *jsonOut {
		return json.NewEncoder(stdout).Encode(map[string]any{
			"items": views,
			"count": len(views),
		})
	}

	if len(views) == 0 {
		fmt.Fprintln(stdout, "no users found")
		return nil
	}
	for _, v := range views {
		fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\tactive=%t\tpassword=%t\tssh_keys=%d\n",
			v.ID, v.Username, v.Role, v.Email, v.IsActive, v.HasPassword, v.SSHKeyCount)
	}
	return nil
}

func runUserSetPassword(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("user set-password", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		username    = fs.String("username", "", "Username or user UUIDv7 (required)")
		password    = fs.String("password", "", "New plaintext password")
		passwordEnv = fs.String("password-env", "", "Environment variable containing new password")
		jsonOut     = fs.Bool("json", false, "Emit structured JSON output")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	userRef := strings.TrimSpace(*username)
	if userRef == "" {
		return fmt.Errorf("%w: --username is required", domain.ErrInvalidInput)
	}

	passwordHash, err := resolvePasswordFlags(fs, *password, *passwordEnv, true)
	if err != nil {
		return err
	}

	_, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	u, err := lookupUserByRef(ctx, store, userRef)
	if err != nil {
		return err
	}
	now := domain.NowUTC()
	if err := store.UpdateUserPasswordHash(ctx, u.ID, passwordHash, now); err != nil {
		return err
	}

	if *jsonOut {
		return json.NewEncoder(stdout).Encode(map[string]any{
			"id":           u.ID,
			"username":     u.Username,
			"has_password": true,
			"updated_at":   now,
		})
	}
	fmt.Fprintf(stdout, "updated password for user %s (%s)\n", u.Username, u.ID)
	return nil
}

func runUserDelete(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("user delete", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		username = fs.String("username", "", "Username or user UUIDv7 (required)")
		jsonOut  = fs.Bool("json", false, "Emit structured JSON output")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	userRef := strings.TrimSpace(*username)
	if userRef == "" && fs.NArg() == 1 {
		userRef = strings.TrimSpace(fs.Arg(0))
	} else if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if userRef == "" {
		return fmt.Errorf("%w: --username is required", domain.ErrInvalidInput)
	}

	_, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	u, err := lookupUserByRef(ctx, store, userRef)
	if err != nil {
		return err
	}
	if err := store.DeleteUser(ctx, u.ID); err != nil {
		return err
	}

	if *jsonOut {
		return json.NewEncoder(stdout).Encode(map[string]any{
			"deleted":  true,
			"id":       u.ID,
			"username": u.Username,
		})
	}
	fmt.Fprintf(stdout, "deleted user %s (%s)\n", u.Username, u.ID)
	return nil
}

func runSSHKey(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printSSHKeyUsage(stdout)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printSSHKeyUsage(stdout)
		return nil
	case "add":
		return runSSHKeyAdd(ctx, args[1:], stdout, stderr)
	case "list":
		return runSSHKeyList(ctx, args[1:], stdout, stderr)
	case "remove":
		return runSSHKeyRemove(ctx, args[1:], stdout, stderr)
	default:
		printSSHKeyUsage(stderr)
		return fmt.Errorf("unknown ssh-key subcommand %q", args[0])
	}
}

func printSSHKeyUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  verset ssh-key add --username <u> (--key <pubkey>|--key-file <path>) [--title <label>] [--json]
  verset ssh-key list --username <u> [--json]
  verset ssh-key remove --username <u> (--index <n>|--key <pubkey>) [--json]
`)
}

func runSSHKeyAdd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("ssh-key add", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		username = fs.String("username", "", "Username or user UUIDv7 (required)")
		keyStr   = fs.String("key", "", "SSH public key string in OpenSSH authorized_keys format")
		keyFile  = fs.String("key-file", "", "Path to SSH public key file (.pub)")
		title    = fs.String("title", "", "Optional key label (defaults to SSH key comment)")
		jsonOut  = fs.Bool("json", false, "Emit structured JSON output")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	userRef := strings.TrimSpace(*username)
	if userRef == "" {
		return fmt.Errorf("%w: --username is required", domain.ErrInvalidInput)
	}
	hasKey := strings.TrimSpace(*keyStr) != ""
	hasFile := strings.TrimSpace(*keyFile) != ""
	if hasKey == hasFile {
		return fmt.Errorf("%w: specify exactly one of --key or --key-file", domain.ErrInvalidInput)
	}

	rawKey := strings.TrimSpace(*keyStr)
	if hasFile {
		data, err := os.ReadFile(strings.TrimSpace(*keyFile))
		if err != nil {
			return fmt.Errorf("read --key-file: %w", err)
		}
		rawKey = strings.TrimSpace(string(data))
	}

	entry, err := parseAndValidateSSHKey(rawKey, strings.TrimSpace(*title))
	if err != nil {
		return err
	}

	_, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	u, err := lookupUserByRef(ctx, store, userRef)
	if err != nil {
		return err
	}

	keys := parseStoredSSHKeys(u.SSHPublicKeysJSON)
	for _, existing := range keys {
		if existing.FingerprintSHA256 == entry.FingerprintSHA256 {
			return fmt.Errorf("%w: ssh key %s is already registered for user %s", domain.ErrConflict, entry.FingerprintSHA256, u.Username)
		}
	}
	keys = append(keys, entry)

	encoded, err := json.Marshal(keys)
	if err != nil {
		return fmt.Errorf("marshal ssh keys: %w", err)
	}
	if err := store.UpdateUserSSHKeys(ctx, u.ID, string(encoded), domain.NowUTC()); err != nil {
		return err
	}

	if *jsonOut {
		return json.NewEncoder(stdout).Encode(map[string]any{
			"user_id":            u.ID,
			"username":           u.Username,
			"index":              len(keys) - 1,
			"id":                 entry.ID,
			"title":              entry.Title,
			"fingerprint_sha256": entry.FingerprintSHA256,
			"public_key":         entry.PublicKey,
			"created_at":         entry.CreatedAt,
		})
	}

	fmt.Fprintf(stdout, "added ssh key [%d] %s (%s) for user %s\n", len(keys)-1, entry.FingerprintSHA256, entry.Title, u.Username)
	return nil
}

func runSSHKeyList(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("ssh-key list", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		username = fs.String("username", "", "Username or user UUIDv7 (required)")
		jsonOut  = fs.Bool("json", false, "Emit structured JSON output")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	userRef := strings.TrimSpace(*username)
	if userRef == "" && fs.NArg() == 1 {
		userRef = strings.TrimSpace(fs.Arg(0))
	} else if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if userRef == "" {
		return fmt.Errorf("%w: --username is required", domain.ErrInvalidInput)
	}

	_, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	u, err := lookupUserByRef(ctx, store, userRef)
	if err != nil {
		return err
	}
	keys := parseStoredSSHKeys(u.SSHPublicKeysJSON)

	type indexedKey struct {
		Index int `json:"index"`
		domain.SSHPublicKey
	}
	items := make([]indexedKey, 0, len(keys))
	for i, k := range keys {
		items = append(items, indexedKey{Index: i, SSHPublicKey: k})
	}

	if *jsonOut {
		return json.NewEncoder(stdout).Encode(map[string]any{
			"user_id":  u.ID,
			"username": u.Username,
			"items":    items,
			"count":    len(items),
		})
	}

	if len(items) == 0 {
		fmt.Fprintf(stdout, "no ssh keys registered for user %s\n", u.Username)
		return nil
	}
	for _, it := range items {
		fmt.Fprintf(stdout, "[%d]\t%s\t%s\t%s\n", it.Index, it.FingerprintSHA256, it.Title, it.PublicKey)
	}
	return nil
}

func runSSHKeyRemove(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("ssh-key remove", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		username = fs.String("username", "", "Username or user UUIDv7 (required)")
		index    = fs.Int("index", -1, "0-based SSH key index to remove")
		keyStr   = fs.String("key", "", "SSH public key string (or SHA-256 fingerprint) to remove")
		jsonOut  = fs.Bool("json", false, "Emit structured JSON output")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	userRef := strings.TrimSpace(*username)
	if userRef == "" {
		return fmt.Errorf("%w: --username is required", domain.ErrInvalidInput)
	}
	hasIndex := flagWasSet(fs, "index")
	hasKey := strings.TrimSpace(*keyStr) != ""
	if hasIndex == hasKey {
		return fmt.Errorf("%w: specify exactly one of --index or --key", domain.ErrInvalidInput)
	}

	_, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	u, err := lookupUserByRef(ctx, store, userRef)
	if err != nil {
		return err
	}
	keys := parseStoredSSHKeys(u.SSHPublicKeysJSON)

	removeIdx := -1
	if hasIndex {
		if *index < 0 || *index >= len(keys) {
			return fmt.Errorf("%w: --index %d out of range (user has %d keys)", domain.ErrInvalidInput, *index, len(keys))
		}
		removeIdx = *index
	} else {
		targetRaw := strings.TrimSpace(*keyStr)
		var targetFP string
		var targetCanon string
		if pubKey, _, _, _, parseErr := ssh.ParseAuthorizedKey([]byte(targetRaw)); parseErr == nil {
			targetFP = ssh.FingerprintSHA256(pubKey)
			targetCanon = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pubKey)))
		}
		for i, k := range keys {
			if targetFP != "" && k.FingerprintSHA256 == targetFP {
				removeIdx = i
				break
			}
			if strings.TrimSpace(k.PublicKey) == targetRaw || (targetCanon != "" && strings.TrimSpace(k.PublicKey) == targetCanon) {
				removeIdx = i
				break
			}
			if k.FingerprintSHA256 == targetRaw || k.ID == targetRaw {
				removeIdx = i
				break
			}
			if existingPub, _, _, _, parseErr := ssh.ParseAuthorizedKey([]byte(k.PublicKey)); parseErr == nil && targetFP != "" {
				if ssh.FingerprintSHA256(existingPub) == targetFP {
					removeIdx = i
					break
				}
			}
		}
		if removeIdx < 0 {
			return fmt.Errorf("%w: matching ssh key not found for user %s", domain.ErrNotFound, u.Username)
		}
	}

	removed := keys[removeIdx]
	updated := append(keys[:removeIdx], keys[removeIdx+1:]...)
	if updated == nil {
		updated = []domain.SSHPublicKey{}
	}
	encoded, err := json.Marshal(updated)
	if err != nil {
		return fmt.Errorf("marshal ssh keys: %w", err)
	}
	if err := store.UpdateUserSSHKeys(ctx, u.ID, string(encoded), domain.NowUTC()); err != nil {
		return err
	}

	if *jsonOut {
		return json.NewEncoder(stdout).Encode(map[string]any{
			"removed":            true,
			"user_id":            u.ID,
			"username":           u.Username,
			"removed_index":      removeIdx,
			"fingerprint_sha256": removed.FingerprintSHA256,
			"remaining":          len(updated),
		})
	}
	fmt.Fprintf(stdout, "removed ssh key [%d] %s from user %s (%d remaining)\n", removeIdx, removed.FingerprintSHA256, u.Username, len(updated))
	return nil
}

func lookupUserByRef(ctx context.Context, store *sqlite.Store, ref string) (*domain.User, error) {
	if domain.ValidateUUIDv7(ref) {
		return store.GetUserByID(ctx, ref)
	}
	return store.GetUserByUsername(ctx, ref)
}

func parseAndValidateSSHKey(rawKey, titleOverride string) (domain.SSHPublicKey, error) {
	trimmed := strings.TrimSpace(rawKey)
	if trimmed == "" {
		return domain.SSHPublicKey{}, fmt.Errorf("%w: ssh public key is empty", domain.ErrInvalidInput)
	}
	if strings.ContainsAny(trimmed, "\r\n") {
		return domain.SSHPublicKey{}, fmt.Errorf("%w: ssh public key must be a single line", domain.ErrInvalidInput)
	}
	if fields := strings.Fields(trimmed); len(fields) > 0 && fields[0] == ssh.KeyAlgoDSA {
		return domain.SSHPublicKey{}, fmt.Errorf("%w: weak ssh-dss keys are rejected", domain.ErrInvalidInput)
	}
	pubKey, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(trimmed))
	if err != nil {
		return domain.SSHPublicKey{}, fmt.Errorf("%w: invalid ssh public key: %v", domain.ErrInvalidInput, err)
	}
	if pubKey.Type() == ssh.KeyAlgoDSA {
		return domain.SSHPublicKey{}, fmt.Errorf("%w: weak ssh-dss keys are rejected", domain.ErrInvalidInput)
	}

	fp := ssh.FingerprintSHA256(pubKey)
	canonical := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pubKey)))
	title := strings.TrimSpace(titleOverride)
	if title == "" {
		title = strings.TrimSpace(comment)
	}
	if title == "" {
		title = pubKey.Type()
	}

	return domain.SSHPublicKey{
		ID:                domain.MustNewID(),
		Title:             title,
		FingerprintSHA256: fp,
		PublicKey:         canonical,
		CreatedAt:         domain.NowUTC(),
	}, nil
}

func parseStoredSSHKeys(rawJSON string) []domain.SSHPublicKey {
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" || trimmed == "null" {
		return []domain.SSHPublicKey{}
	}
	var rawEntries []json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &rawEntries); err != nil {
		return []domain.SSHPublicKey{}
	}

	out := make([]domain.SSHPublicKey, 0, len(rawEntries))
	for _, raw := range rawEntries {
		var obj struct {
			ID                string `json:"id"`
			Title             string `json:"title"`
			FingerprintSHA256 string `json:"fingerprint_sha256"`
			Fingerprint       string `json:"fingerprint"`
			PublicKey         string `json:"public_key"`
			CreatedAt         string `json:"created_at"`
		}
		if err := json.Unmarshal(raw, &obj); err == nil && (obj.PublicKey != "" || obj.FingerprintSHA256 != "" || obj.Fingerprint != "") {
			fp := strings.TrimSpace(obj.FingerprintSHA256)
			if fp == "" {
				fp = strings.TrimSpace(obj.Fingerprint)
			}
			if fp == "" && strings.TrimSpace(obj.PublicKey) != "" {
				if pub, _, _, _, pErr := ssh.ParseAuthorizedKey([]byte(obj.PublicKey)); pErr == nil {
					fp = ssh.FingerprintSHA256(pub)
				}
			}
			out = append(out, domain.SSHPublicKey{
				ID:                obj.ID,
				Title:             obj.Title,
				FingerprintSHA256: fp,
				PublicKey:         strings.TrimSpace(obj.PublicKey),
				CreatedAt:         obj.CreatedAt,
			})
			continue
		}
		var plain string
		if err := json.Unmarshal(raw, &plain); err == nil && strings.TrimSpace(plain) != "" {
			plain = strings.TrimSpace(plain)
			fp := plain
			title := "ssh-key"
			if pub, comment, _, _, pErr := ssh.ParseAuthorizedKey([]byte(plain)); pErr == nil {
				fp = ssh.FingerprintSHA256(pub)
				if strings.TrimSpace(comment) != "" {
					title = strings.TrimSpace(comment)
				} else {
					title = pub.Type()
				}
			}
			out = append(out, domain.SSHPublicKey{
				Title:             title,
				FingerprintSHA256: fp,
				PublicKey:         plain,
			})
		}
	}
	return out
}
