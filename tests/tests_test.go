package tests_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"testing"

	"go.laravel.com/ai"
	"go.laravel.com/config"
	"go.laravel.com/httpclienttest"

	"app/services"
	"app/tests"
)

var errNetworkBlocked = errors.New("the test tried to reach the network")

func TestDeveloperAIKeysNeverReachAProvider(t *testing.T) {
	// The AI providers don't use the client that httpclienttest fakes, only the default transport...
	original := http.DefaultTransport
	http.DefaultTransport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errNetworkBlocked
	}}
	t.Cleanup(func() { http.DefaultTransport = original })

	for _, name := range []string{
		"ANTHROPIC_API_KEY", "ELEVENLABS_API_KEY", "GEMINI_API_KEY", "LARAVEL_CLOUD_MODEL_GATEWAY_API_KEY",
		"OLLAMA_API_KEY", "OPENAI_API_KEY", "TYPESAFE_API_KEY", "XAI_API_KEY",
	} {
		t.Setenv(name, "developer-key")
	}
	t.Setenv("OLLAMA_URL", "https://ollama.example.com/v1")

	for _, provider := range []string{"anthropic", "gemini", "laravel-cloud", "ollama", "openai", "xai"} {
		t.Run(provider, func(t *testing.T) {
			t.Setenv("AI_PROVIDER", provider)
			client := tests.New(t)
			httpclienttest.New(client).PreventStrayRequests()

			_, err := ai.Agent("unfaked").Prompt("Halo").Run(client.Context())

			if err == nil || errors.Is(err, errNetworkBlocked) {
				t.Errorf("expected the agent to stop before sending a request, got %v", err)
			}
			providers := config.From(client.Context()).AI
			for name, key := range map[string]string{
				"anthropic": providers.Anthropic.APIKey, "elevenlabs": providers.ElevenLabs.APIKey,
				"gemini": providers.Gemini.APIKey, "laravel-cloud": providers.LaravelCloud.APIKey,
				"ollama": providers.Ollama.APIKey, "openai": providers.OpenAI.APIKey,
				"typesafe": providers.TypeSafe.APIKey, "xai": providers.XAI.APIKey,
			} {
				if key != "" {
					t.Errorf("expected no %s key in tests", name)
				}
			}
		})
	}
}

func TestForgottenWeatherFakesStayOnThisMachine(t *testing.T) {
	t.Setenv("WEATHER_BASE_URL", "https://api.open-meteo.com")
	client := tests.New(t)
	provider := httpclienttest.New(client).Respond("*", httpclienttest.FailedConnection())

	services.From(client.Context()).Weather.Current(client.Context())

	provider.AssertSent(func(req *httpclienttest.Request) bool {
		sent, err := url.Parse(req.URL)
		return err == nil && sent.Hostname() == "127.0.0.1"
	})
}
