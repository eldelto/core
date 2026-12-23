package auth

import (
	"strings"
	"testing"

	. "github.com/eldelto/core/internal/testutils"
	"pgregory.net/rapid"
)

// Role

func generateRole() *rapid.Generator[Role] {
	return rapid.Custom(func(t *rapid.T) Role {
		raw := rapid.UintMax(uint(RoleAdmin)).Draw(t, "raw role")
		return Role(raw)
	})
}

func TestRoleParsing(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		r := generateRole().Draw(t, "role")
		r2 := ParseRole(r.String())
		AssertEquals(t, r, r2, "must be the same role")
	})
}

// Status
func generateStatus() *rapid.Generator[Status] {
	return rapid.Custom(func(t *rapid.T) Status {
		raw := rapid.UintMax(uint(StatusDeletionPending)).Draw(t, "raw status")
		return Status(raw)
	})
}

func TestStatusParsing(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := generateStatus().Draw(t, "status")
		s2 := ParseStatus(s.String())
		AssertEquals(t, s, s2, "must be the same status")
	})
}

// Resources

func resourceSegment() *rapid.Generator[string] {
	return rapid.OneOf(
		rapid.StringMatching(`[A-z]+`),
		rapid.StringMatching(`\.[A-z]+`),
	)
}

func invalidResourceSegment() *rapid.Generator[string] {
	return rapid.OneOf(
		rapid.StringMatching(`\*+`),
	)
}

func generateResource() *rapid.Generator[Resource] {
	return rapid.Custom(func(t *rapid.T) Resource {
		segmentCount := rapid.UintRange(1, 100).Draw(t, "resource segment count")
		segments := make([]string, segmentCount)
		for i := range segments {
			segments[i] = resourceSegment().Draw(t, "resource segment")
		}

		if len(segments) > 1 {
			segments[segmentCount-1] = rapid.StringMatching(`\*?\*?`).Draw(t, "resource last part")
		}

		resource := NewResource(segments...)
		return resource
	})
}

func TestValidResource(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		r := generateResource().Draw(t, "resource")
		AssertNotEquals(t, "", string(r), "must not be empty")
		AssertEquals(t, false, strings.Contains(string(r), "/./"),
			"must not contain relative path symbols")
		AssertEquals(t, false, strings.Contains(string(r), "/../"),
			"must not contain parent path symbols")
	})
}

func TestInvalidResource(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		segmentCount := rapid.UintMax(1000).Draw(t, "resource segment count")
		segments := make([]string, segmentCount)

		// Force the invalid segment to not be the last one as this is
		// sometimes a valid configuration.
		invalidSegmentRange := len(segments) - 2
		if invalidSegmentRange < 0 {
			invalidSegmentRange = 0
		}
		invalidSegment := int(rapid.UintMax(uint(invalidSegmentRange)).Draw(t, "invalid segment index"))

		if len(segments) > 0 {
			for i := range segments {
				if i == invalidSegment {
					segments[i] = invalidResourceSegment().Draw(t, "invalid resource segment")
				} else {
					segments[i] = resourceSegment().Draw(t, "resource segment")
				}
			}
		}

		raw := "/" + strings.Join(segments, "/")
		AssertPanic(t, func() { NewResource(raw) }, "invalid resource")
	})
}

// Capabilities

func generatePermission() *rapid.Generator[Permission] {
	return rapid.Custom(func(t *rapid.T) Permission {
		raw := rapid.UintMax(uint(PermissionOwner)).Draw(t, "raw permission")
		return Permission(raw)
	})
}

func generateScopes() *rapid.Generator[Scopes] {
	return rapid.Custom(func(t *rapid.T) Scopes {
		max := rapid.IntMin(1).Draw(t, "scope max")
		resources := rapid.SliceOfN(generateResource(), 1, max).
			Draw(t, "resources")

		scopes := Scopes{}
		for _, r := range resources {
			perm := generatePermission().Draw(t, "permission")
			scopes.Add(perm, r)
		}

		return scopes
	})
}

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
		matchScopes.Add(PermissionRead, NewResource(base, "*"))
		cap := CapabilityCtx{Scopes: matchScopes}
		AssertNoError(t, cap.RequireRead(resource), "match wildcard")

		// Other resource base
		failScopes := Scopes{}
		failScopes.Add(PermissionRead, NewResource("/other",
			string(generateResource().Draw(t, "fail prefix"))))
		cap = CapabilityCtx{Scopes: failScopes}
		AssertError(t, cap.RequireRead(resource), "not match wildcard")

		// Shorter resource base
		len := rapid.IntRange(2, len(base)-1).Draw(t, "base slice")
		shortBase := base[:len]
		failScopes = Scopes{}
		failScopes.Add(PermissionRead, NewResource(shortBase, "*"))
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
