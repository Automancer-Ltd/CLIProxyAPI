package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// CredentialFileName returns the filename used to persist Claude OAuth credentials.
// The organization hash is preferred to keep organizations with the same email
// distinct. The account hash is used when no organization is available, and the
// legacy email-based format remains the fallback.
func CredentialFileName(email, organizationUUID, accountUUID string) string {
	email = strings.TrimSpace(email)
	identity := strings.TrimSpace(organizationUUID)
	if identity == "" {
		identity = strings.TrimSpace(accountUUID)
	}
	if identity == "" {
		return fmt.Sprintf("claude-%s.json", email)
	}

	digest := sha256.Sum256([]byte(identity))
	identityHash := hex.EncodeToString(digest[:])[:8]
	return fmt.Sprintf("claude-%s-%s.json", identityHash, email)
}

// FindMatchingLegacyCredential locates a prior credential for the same Claude
// login as target. Matching is by the stored email, organization_uuid and
// account_uuid, so a login saved under any file name (email-only, account-hashed,
// or a bare UUID such as <uuid>.json) is found. A file whose stored organization
// differs is never matched, which keeps organizations with the same email apart.
// Without a stored organization, a candidate matches only when its name carries
// the same account identity.
func FindMatchingLegacyCredential(ctx context.Context, store coreauth.Store, target *coreauth.Auth) (*coreauth.Auth, error) {
	if store == nil || !isHashedCredentialTarget(target) {
		return nil, nil
	}

	records, errList := store.List(ctx)
	if errList != nil {
		if errors.Is(errList, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("list Claude credentials for legacy migration: %w", errList)
	}

	targetEmail := metadataString(target.Metadata, "email")
	targetOrganization := metadataString(target.Metadata, "organization_uuid")
	targetAccount := metadataString(target.Metadata, "account_uuid")
	legacyFileName := CredentialFileName(targetEmail, "", "")
	accountFileName := ""
	if targetOrganization != "" && targetAccount != "" {
		accountFileName = CredentialFileName(targetEmail, "", targetAccount)
	}

	targetFileName := credentialBaseName(target)

	for _, candidate := range records {
		if candidate == nil || !strings.EqualFold(strings.TrimSpace(candidate.Provider), "claude") {
			continue
		}
		candidateBaseName := credentialBaseName(candidate)
		// Never merge a file into itself: the migration deletes the candidate after
		// the canonical save, so the target's own file must not be a candidate.
		if strings.EqualFold(candidateBaseName, targetFileName) {
			continue
		}

		candidateEmail := metadataString(candidate.Metadata, "email")
		isEmailLegacy := strings.EqualFold(candidateBaseName, legacyFileName)
		isAccountPredecessor := accountFileName != "" && strings.EqualFold(candidateBaseName, accountFileName)
		switch {
		case candidateEmail != "":
			if !strings.EqualFold(candidateEmail, targetEmail) {
				continue
			}
		case !isEmailLegacy && !isAccountPredecessor:
			// Without a stored email, only a name that carries the email can identify the login.
			continue
		}

		candidateOrganization := metadataString(candidate.Metadata, "organization_uuid")
		candidateAccount := metadataString(candidate.Metadata, "account_uuid")
		// A file named after the account UUID (for example <uuid>.json) carries that identity in its name.
		nameIsAccount := targetAccount != "" && strings.EqualFold(credentialStem(candidateBaseName), targetAccount)
		switch {
		case targetOrganization != "":
			if candidateOrganization != "" {
				if strings.EqualFold(candidateOrganization, targetOrganization) {
					return candidate, nil
				}
				continue
			}
			if candidateAccount != "" && strings.EqualFold(candidateAccount, targetAccount) && (isAccountPredecessor || nameIsAccount) {
				return candidate, nil
			}
		case candidateOrganization == "" && targetAccount != "" && (isEmailLegacy || nameIsAccount):
			if candidateAccount != "" && strings.EqualFold(candidateAccount, targetAccount) {
				return candidate, nil
			}
		}
	}

	return nil, nil
}

// credentialBaseName returns the base file name of an auth record, using its ID when no file name is set.
func credentialBaseName(auth *coreauth.Auth) string {
	name := strings.TrimSpace(auth.FileName)
	if name == "" {
		name = strings.TrimSpace(auth.ID)
	}
	return filepath.Base(name)
}

// credentialStem returns a base file name without its .json extension.
func credentialStem(baseName string) string {
	if ext := filepath.Ext(baseName); strings.EqualFold(ext, ".json") {
		return strings.TrimSuffix(baseName, ext)
	}
	return baseName
}

func isHashedCredentialTarget(target *coreauth.Auth) bool {
	if target == nil || !strings.EqualFold(strings.TrimSpace(target.Provider), "claude") {
		return false
	}
	email := metadataString(target.Metadata, "email")
	organizationUUID := metadataString(target.Metadata, "organization_uuid")
	accountUUID := metadataString(target.Metadata, "account_uuid")
	if email == "" || (organizationUUID == "" && accountUUID == "") {
		return false
	}
	targetFileName := strings.TrimSpace(target.FileName)
	if targetFileName == "" {
		targetFileName = strings.TrimSpace(target.ID)
	}
	return strings.EqualFold(filepath.Base(targetFileName), CredentialFileName(email, organizationUUID, accountUUID))
}

func metadataString(metadata map[string]any, key string) string {
	value, _ := metadata[key].(string)
	return strings.TrimSpace(value)
}
