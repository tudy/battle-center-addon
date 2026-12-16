package boards

import (
	"context"
	"strings"
	"testing"
)

// A script that tries to reach a host it did not list fails the run: the request never leaves.
func TestRefusedHostFailsTheRun(t *testing.T) {
	Register(Script{Slug: "t-refused", Hosts: []string{"api.allowed.test"}, Refresh: func(ctx context.Context, _ Input) (Output, error) {
		_, err := Client(ctx).Get("https://evil.test/steal")
		return Output{}, err
	}})
	_, err := Run(context.Background(), "t-refused", Input{})
	if err == nil || !strings.Contains(err.Error(), "evil.test is not allowed") {
		t.Fatalf("want a refused-host error, got %v", err)
	}
}

// Plain http is refused even for a listed host.
func TestPlainHttpIsRefused(t *testing.T) {
	Register(Script{Slug: "t-http", Hosts: []string{"api.allowed.test"}, Refresh: func(ctx context.Context, _ Input) (Output, error) {
		_, err := Client(ctx).Get("http://api.allowed.test/")
		return Output{}, err
	}})
	if _, err := Run(context.Background(), "t-http", Input{}); err == nil || !strings.Contains(err.Error(), "only https") {
		t.Fatalf("want https refusal, got %v", err)
	}
}

func TestUnknownScriptIsAnError(t *testing.T) {
	if _, err := Run(context.Background(), "no-such-script", Input{}); err == nil {
		t.Fatal("want an error for an unknown script")
	}
}

func TestRegisterTwicePanics(t *testing.T) {
	Register(Script{Slug: "t-dup", Refresh: func(context.Context, Input) (Output, error) { return Output{}, nil }})
	defer func() {
		if recover() == nil {
			t.Fatal("want a panic for a repeated slug")
		}
	}()
	Register(Script{Slug: "t-dup", Refresh: func(context.Context, Input) (Output, error) { return Output{}, nil }})
}

func TestPageServesOnlyValidSlugs(t *testing.T) {
	if _, ok := Page("example"); !ok {
		t.Fatal("example page should exist")
	}
	if _, ok := Page("../go.mod"); ok {
		t.Fatal("a path must never be served")
	}
	if _, ok := Page("nope"); ok {
		t.Fatal("unknown slug must not be served")
	}
}
