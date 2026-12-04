package cloudruntime

import (
	"context"
	"fmt"
	"testing"

	"golang.org/x/oauth2/google"
	"gotest.tools/v3/assert"
)

func TestResolveProjectID(t *testing.T) {
	t.Run("on GCE", func(t *testing.T) {
		const expected = "foo"
		withOnGCE(t, true)
		withMetadataProjectID(t, expected, nil)
		actual, ok := ResolveProjectID(t.Context())
		assert.Assert(t, ok)
		assert.Equal(t, expected, actual)
	})

	t.Run("default credentials", func(t *testing.T) {
		const expected = "foo"
		withOnGCE(t, false)
		withGoogleDefaultCredentials(t, &google.Credentials{ProjectID: expected}, nil)
		actual, ok := ResolveProjectID(t.Context())
		assert.Assert(t, ok)
		assert.Equal(t, expected, actual)
	})

	t.Run("missing default credentials", func(t *testing.T) {
		withOnGCE(t, false)
		withGoogleDefaultCredentials(t, nil, fmt.Errorf("not found"))
		actual, ok := ResolveProjectID(t.Context())
		assert.Assert(t, !ok)
		assert.Equal(t, "", actual)
	})
}

func TestResolveServiceAccount(t *testing.T) {
	t.Run("on GCE", func(t *testing.T) {
		const expected = "foo@bar.iam.gserviceaccount.com"
		withOnGCE(t, true)
		withMetadataEmail(t, "default", expected, nil)
		actual, ok := ResolveServiceAccount(t.Context())
		assert.Assert(t, ok)
		assert.Equal(t, expected, actual)
	})

	t.Run("default credentials", func(t *testing.T) {
		const expected = "foo@bar.iam.gserviceaccount.com"
		withOnGCE(t, false)
		withGoogleDefaultCredentials(t, &google.Credentials{
			JSON: []byte(fmt.Sprintf(`{"type":"service_account","client_email":"%s"}`, expected)),
		}, nil)
		actual, ok := ResolveServiceAccount(t.Context())
		assert.Assert(t, ok)
		assert.Equal(t, expected, actual)
	})

	t.Run("user default credentials", func(t *testing.T) {
		withOnGCE(t, false)
		withGoogleDefaultCredentials(t, &google.Credentials{
			JSON: []byte(`{"type":"user","client_email":"foo@example.com"}`),
		}, nil)
		actual, ok := ResolveServiceAccount(t.Context())
		assert.Assert(t, !ok)
		assert.Equal(t, "", actual)
	})

	t.Run("missing default credentials", func(t *testing.T) {
		withOnGCE(t, false)
		withGoogleDefaultCredentials(t, nil, fmt.Errorf("not found"))
		actual, ok := ResolveServiceAccount(t.Context())
		assert.Assert(t, !ok)
		assert.Equal(t, "", actual)
	})

	t.Run("invalid default credentials", func(t *testing.T) {
		withOnGCE(t, false)
		withGoogleDefaultCredentials(t, &google.Credentials{JSON: []byte(`foo`)}, nil)
		actual, ok := ResolveServiceAccount(t.Context())
		assert.Assert(t, !ok)
		assert.Equal(t, "", actual)
	})
}

func withGoogleDefaultCredentials(t *testing.T, credentials *google.Credentials, err error) {
	prev := googleFindDefaultCredentials
	googleFindDefaultCredentials = func(_ context.Context, _ ...string) (*google.Credentials, error) {
		return credentials, err
	}
	t.Cleanup(func() {
		googleFindDefaultCredentials = prev
	})
}

func withMetadataProjectID(t *testing.T, value string, err error) {
	prev := metadataProjectIDWithContext
	metadataProjectIDWithContext = func(context.Context) (string, error) {
		return value, err
	}
	t.Cleanup(func() {
		metadataProjectIDWithContext = prev
	})
}

func withMetadataEmail(t *testing.T, expectedServiceAccount, value string, err error) {
	prev := metadataEmailWithContext
	metadataEmailWithContext = func(_ context.Context, serviceAccount string) (string, error) {
		assert.Equal(t, expectedServiceAccount, serviceAccount)
		return value, err
	}
	t.Cleanup(func() {
		metadataEmailWithContext = prev
	})
}

func withOnGCE(t *testing.T, value bool) {
	prev := metadataOnGCE
	metadataOnGCE = func() bool {
		return value
	}
	t.Cleanup(func() {
		metadataOnGCE = prev
	})
}
