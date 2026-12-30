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

func generateResourceSegment() *rapid.Generator[string] {
	return rapid.OneOf(
		rapid.StringMatching(`[A-z]+`),
		rapid.StringMatching(`\.[A-z]+`),
	)
}

func generateInvalidResourceSegment() *rapid.Generator[string] {
	return rapid.OneOf(
		rapid.StringMatching(`\*+`),
		rapid.StringMatching(`(\.\.)`),
	)
}

func generateResourceSegments() *rapid.Generator[[]string] {
	return rapid.Custom(func(t *rapid.T) []string {
		segmentCount := rapid.UintRange(1, 100).Draw(t, "resource segment count")
		// TODO: Use rapid.SliceOfN
		segments := make([]string, segmentCount)
		for i := range segments {
			segments[i] = generateResourceSegment().Draw(t, "resource segment")
		}

		return segments
	})
}

func generateResourceWithoutWildcards() *rapid.Generator[Resource] {
	return rapid.Custom(func(t *rapid.T) Resource {
		segments := generateResourceSegments().Draw(t, "resource segments")
		resource := NewResource(segments...)
		return resource
	})
}

func generateResource() *rapid.Generator[Resource] {
	return rapid.Custom(func(t *rapid.T) Resource {
		segments := generateResourceSegments().Draw(t, "resource segments")
		if len(segments) > 1 {
			segments[len(segments)-1] = rapid.StringMatching(`\*?\*?`).Draw(t, "resource last part")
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
					segments[i] = generateInvalidResourceSegment().Draw(t, "invalid resource segment")
				} else {
					segments[i] = generateResourceSegment().Draw(t, "resource segment")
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

func TestRequires_AlwaysMatches(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		perm := generatePermission().Draw(t, "permission")
		resource := generateResource().Draw(t, "scope resource")
		scopes := Scopes{}

		scopes.Add(perm, resource)
		cap := CapabilityCtx{Scopes: scopes}

		var requiredPerm Permission
		for {
			requiredPerm = generatePermission().Draw(t, "permission")
			if requiredPerm <= perm {
				break
			}
		}

		err := cap.Requires(requiredPerm, resource)
		AssertNoError(t, err, "permission check")
	})
}

func TestRequires_NeverMatchesPermission(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		requiredPerm := PermissionWrite
		resource := generateResource().Draw(t, "scope resource")
		scopes := Scopes{}

		var perm Permission
		for {
			perm = generatePermission().Draw(t, "permission")
			if requiredPerm > perm {
				break
			}
		}
		scopes.Add(perm, resource)
		cap := CapabilityCtx{Scopes: scopes}

		err := cap.Requires(requiredPerm, resource)
		AssertError(t, err, "permission check")
	})
}

func TestRequires_NeverMatchesResource(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		perm := generatePermission().Draw(t, "permission")
		resource := generateResourceWithoutWildcards().Draw(t, "scope resource")
		scopes := Scopes{}

		var otherResource Resource
		for {
			otherResource = generateResource().Draw(t, "other resource")
			if resource != otherResource {
				break
			}
		}

		scopes.Add(perm, resource)
		cap := CapabilityCtx{Scopes: scopes}

		err := cap.Requires(perm, otherResource)
		AssertError(t, err, "permission check")
	})
}

func TestRequires_SegmentWildcardAlwaysMatches(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		perm := generatePermission().Draw(t, "permission")
		baseResource := generateResourceWithoutWildcards().Draw(t, "base resource")
		resource := baseResource.JoinPath("*")
		t.Logf("resource: %q", resource)

		scopes := Scopes{}
		scopes.Add(perm, resource)

		cap := CapabilityCtx{Scopes: scopes}

		segment := generateResourceSegment().Draw(t, "other resource segment")
		otherResource := baseResource.JoinPath(segment)
		t.Logf("other resource: %q", otherResource)

		err := cap.Requires(perm, otherResource)
		AssertNoError(t, err, "permission check")
	})
}

func TestRequires_SegmentWildcardNeverMatches(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		perm := generatePermission().Draw(t, "permission")
		baseResource := generateResourceWithoutWildcards().Draw(t, "base resource")
		resource := baseResource.JoinPath("*")
		t.Logf("resource: %q", resource)

		scopes := Scopes{}
		scopes.Add(perm, resource)

		cap := CapabilityCtx{Scopes: scopes}

		segment := generateResourceSegment().Draw(t, "other resource segment")
		otherResource := baseResource.JoinPath("other", segment)
		t.Logf("other resource: %q", otherResource)

		err := cap.Requires(perm, otherResource)
		AssertError(t, err, "permission check")
	})
}

func TestRequires_PathWildcardAlwaysMatches(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		perm := generatePermission().Draw(t, "permission")
		baseResource := generateResourceWithoutWildcards().Draw(t, "base resource")
		resource := baseResource.JoinPath("**")
		t.Logf("resource: %q", resource)

		scopes := Scopes{}
		scopes.Add(perm, resource)

		cap := CapabilityCtx{Scopes: scopes}

		path := generateResource().Draw(t, "other resource path")
		otherResource := baseResource.JoinPath(string(path))
		t.Logf("other resource: %q", otherResource)

		err := cap.Requires(perm, otherResource)
		AssertNoError(t, err, "permission check")
	})
}

func TestRequires_PathWildcardNeverMatches(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		perm := generatePermission().Draw(t, "permission")
		baseResource := generateResourceWithoutWildcards().Draw(t, "base resource")
		resource := baseResource.JoinPath("**")
		t.Logf("resource: %q", resource)

		scopes := Scopes{}
		scopes.Add(perm, resource)

		cap := CapabilityCtx{Scopes: scopes}

		var otherResource Resource
		for {
			otherResource = generateResource().Draw(t, "other resource")
			if !strings.HasPrefix(string(otherResource), string(baseResource)) {
				break
			}
		}
		t.Logf("other resource: %q", otherResource)

		err := cap.Requires(perm, otherResource)
		AssertError(t, err, "permission check")
	})
}

// TODO:
// Capabilities
// - Set & FromContext return the same capability
// - Issue
// - IssueShortLived
// - Revoke
// - AsServiceUser
// - must not match retired or expired capabilities (needs to be tested via the middleware?)
