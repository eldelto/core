package auth

import (
	"strings"
	"testing"

	. "github.com/eldelto/core/internal/testutils"
	"pgregory.net/rapid"
)

// Resources
// - must be absolute paths
// - can't contain '.' or '..'
// - can't contain empty segments
// - can end in either '*' or '**'
// - '*' matches anything for that segment but no sub-segements
// - '**' matches any sub-segements

// Capabilities
// - always have a user
// - Read does not match Write or Owner
// - Write matches Read but not Owner
// - Owner matches Read and Write
// - match concrete paths with the required permission
// - match wildcard segments '*' with permissions
// - match wildcard paths '**' with permissions
// - must not match retired or expired capabilities
// - Set & FromContext return the same capability
// - Issue
// - IssueShortLived
// - Revoke
// - AsServiceUser

func TestRequireRead_ExactMatch(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		sourceScopes := generateScopes().Draw(t, "scopes")
		resource := generateResource().Draw(t, "resource")

		scopes := Scopes{}
		for res, perm := range sourceScopes {
			if strings.HasSuffix(string(res), "*") {
				continue
			}
			scopes[res] = perm
		}
		cap := CapabilityCtx{Scopes: scopes}

		err := cap.RequireRead(resource)
		if perm, ok := scopes[resource]; ok && perm != PermissionNone {
			AssertNoError(t, err, "reading is allowed")
		} else {
			AssertError(t, err, "reading is not allowed")
		}
	})
}

func TestRequireRead_PrefixMatch(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		base := "/base"
		resource := Resource(
			base + strings.TrimRight(string(generateResource().Draw(t, "suffix")), "*"))

		matchScopes := Scopes{}
		matchScopes.Add(PermissionRead, string(base), "*")
		cap := CapabilityCtx{Scopes: matchScopes}
		AssertNoError(t, cap.RequireRead(resource), "match wildcard")

		// Other resource base
		failScopes := Scopes{}
		failScopes.Add(PermissionRead, "/other",
			string(generateResource().Draw(t, "fail prefix")))
		cap = CapabilityCtx{Scopes: failScopes}
		AssertError(t, cap.RequireRead(resource), "not match wildcard")

		// Shorter resource base
		len := rapid.IntRange(2, len(base)-1).Draw(t, "base slice")
		shortBase := base[:len]
		failScopes = Scopes{}
		failScopes.Add(PermissionRead, shortBase, "*")
		cap = CapabilityCtx{Scopes: failScopes}
		AssertError(t, cap.RequireRead(resource), "not match partial base")
	})
}

func TestRequireWrite_ExactMatch(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		sourceScopes := generateScopes().Draw(t, "scopes")
		resource := generateResource().Draw(t, "resource")

		scopes := Scopes{}
		for res, perm := range sourceScopes {
			if strings.HasSuffix(string(res), "*") {
				continue
			}
			scopes[res] = perm
		}
		cap := CapabilityCtx{Scopes: scopes}

		err := cap.RequireWrite(resource)
		if perm, ok := scopes[resource]; ok &&
			(perm == PermissionWrite || perm == PermissionOwner) {
			AssertNoError(t, err, "reading is allowed")
		} else {
			AssertError(t, err, "reading is not allowed")
		}
	})
}

func TestRequireUser(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		user := generateUser().Draw(t, "user")
		resource := generateResource().Draw(t, "resource")

		scopes := Scopes{}
		scopes.Add(PermissionRead, string(resource))

		cap := CapabilityCtx{Scopes: scopes}
		_, err := cap.RequireUser()
		AssertError(t, err, "has no user")

		cap = CapabilityCtx{Scopes: scopes, User: &user}
		u, err := cap.RequireUser()
		AssertNoError(t, err, "has a user")
		AssertEquals(t, user, u, "returns the same user")
	})
}
