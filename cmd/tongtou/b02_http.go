package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

// Only a complete, explicit provider refusal may authorize a distinct,
// tool-free request. Never infer this result from an error substring.
var errB02ToolsRejected = errors.New("provider explicitly rejected native tools")

// b02ProviderPost protects a single on-wire request, including each tool
// continuation and blind review. The verifier consumes the protocol-specific
// final response before the caller can use a tool or send another round.
func (a *webApp) b02ProviderPost(effect b02Effect, client *http.Client, req *http.Request,
	preset adapter.OpenAICompatPreset, key string, verify func(*http.Response) error) error {
	rejected := false
	err := b02Dispatch(effect, func() (b02Result, error) {
		if !a.studio.gatewayStillActive(preset, key) {
			return b02Result{}, errGatewayChanged
		}
		resp, err := client.Do(req)
		if err != nil {
			return b02Result{}, b02PostError(err, preset)
		}
		defer resp.Body.Close()
		observeResponse(req.Context(), resp)
		hash := sha256.New()
		resp.Body = io.NopCloser(io.TeeReader(resp.Body, hash))
		err = verify(resp)
		rejected = err == errB02ToolsRejected
		if err != nil && !rejected {
			return b02Result{}, err
		}
		if err := req.Context().Err(); err != nil {
			return b02Result{}, err
		}
		// Commit to the bytes consumed, without storing answer text or headers.
		evidence := fmt.Sprintf("http.v1 status=%d body-sha256=%x", resp.StatusCode, hash.Sum(nil))
		return b02Result{Verified: true, Evidence: evidence}, nil
	})
	if err == nil && rejected {
		return errB02ToolsRejected
	}
	return err
}

func b02PostError(err error, preset adapter.OpenAICompatPreset) error {
	if errors.Is(err, adapter.ErrRelaySSRFBlocked) {
		return adapter.ErrRelaySSRFBlocked
	}
	if preset.Name == "ollama" {
		return fmt.Errorf("cannot connect to local Ollama (%s): ensure ollama serve is running", preset.BaseURL)
	}
	return fmt.Errorf("request to %s failed: %w", preset.Name, err)
}

// Both assistant text and a complete tool request are verifiable provider
// outcomes. Reasoning-only frames and malformed calls do not qualify.
func (a *webApp) b02OpenAIRound(effect b02Effect, client *http.Client, req *http.Request,
	preset adapter.OpenAICompatPreset, key string, withTools bool, emit deltaFunc) (string, string, []httpToolCall, int, error) {
	var text, reason string
	var calls []httpToolCall
	var status int
	err := a.b02ProviderPost(effect, client, req, preset, key, func(resp *http.Response) error {
		var parseErr error
		text, reason, calls, status, parseErr = a.parseOpenAIRound(resp, preset, withTools, emit, int(req.ContentLength))
		if parseErr != nil {
			return parseErr
		}
		if len(calls) > 0 {
			if !withTools || !validOpenAITools(calls) {
				return errors.New("invalid or unexpected provider tool request")
			}
		} else if strings.TrimSpace(text) == "" {
			return errors.New("provider returned no final answer text")
		}
		return nil
	})
	return text, reason, calls, status, err
}
