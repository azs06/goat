package main

import (
	"testing"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
)

func TestProviderCacheIsSafeToShare(t *testing.T) {
	c := &config{providers: map[string]provider.Provider{provider.OpenAI: nil}}
	testutil.Hammer(
		func(int) {
			if _, err := c.provider(provider.OpenAI); err != nil {
				t.Error(err)
			}
		},
		func(int) { c.cachedProvider(provider.DeepSeek) },
		func(int) { c.forgetProviders(func(name string) bool { return name == provider.DeepSeek }) },
	)
	if _, cached := c.providers[provider.OpenAI]; !cached {
		t.Fatal("expected the cached client to stay")
	}
}
