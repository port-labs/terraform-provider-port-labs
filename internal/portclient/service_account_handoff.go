// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Credential hand-off (owner decision H1). When the caller asks for it, the credentials of a new service
// account (the client ID and the client secret, both returned once by the create response) are written to two
// organization secrets and proven with one access token request. All of it happens inside
// CreateServiceAccountWithHandoff: the pair and the token live only in local variables of that function, are
// never formatted into an error and never logged. Nothing outside this file sees the client secret or the
// token; only the client ID, which is not a secret, is returned in the outcome.

const (
	serviceAccountSecretsPath      = "/v1/organization/secrets"
	serviceAccountHandoffDescribes = "Port service account credential written by Terraform (port_service_account)"
	serviceAccountHandoffIDSuffix  = "_client_id"
	serviceAccountHandoffKeySuffix = "_client_secret"

	// ServiceAccountHandoffMaxBaseLength is the longest secret name base: base plus _client_secret must fit the
	// 100 characters Port allows for a secret name.
	ServiceAccountHandoffMaxBaseLength = 86
)

// Steps of the hand-off that can fail, as reported in ServiceAccountHandoffOutcome.Step.
const (
	ServiceAccountHandoffStepPrecheck           = "precheck"
	ServiceAccountHandoffStepCreate             = "create"
	ServiceAccountHandoffStepDecode             = "decode"
	ServiceAccountHandoffStepMissingCredentials = "missing_credentials"
	ServiceAccountHandoffStepSecretWrite        = "secret_write"
	ServiceAccountHandoffStepTokenCheck         = "token_check"
)

// ErrServiceAccountHandoff is returned when the hand-off failed after its pre-check. ServiceAccountHandoffOutcome
// says where and what was rolled back.
var ErrServiceAccountHandoff = errors.New("service account credentials hand-off failed")

// ErrServiceAccountHandoffSecretExists is returned when an organization secret of the hand-off already exists.
var ErrServiceAccountHandoffSecretExists = errors.New("organization secret already exists")

// serviceAccountHandoffRollbackTimeout bounds the rollback, which runs after the request context may be done.
const serviceAccountHandoffRollbackTimeout = 2 * time.Minute

// ServiceAccountHandoffSecretNames returns the names of the two organization secrets for a base name.
func ServiceAccountHandoffSecretNames(base string) (clientID, clientSecret string) {
	return base + serviceAccountHandoffIDSuffix, base + serviceAccountHandoffKeySuffix
}

// ServiceAccountHandoffFailure is one failed rollback step. It holds no Port message and no credential.
type ServiceAccountHandoffFailure struct {
	Step    string
	Status  int
	Code    string
	TraceID string
}

// ServiceAccountHandoffRollback says what the rollback did after a failed hand-off.
type ServiceAccountHandoffRollback struct {
	// Ran is true when a rollback was attempted.
	Ran bool
	// AccountGone is true when the service account was deleted, or was already gone.
	AccountGone bool
	// AccountDisabled is true when the account is known to be disabled.
	AccountDisabled bool
	// DeletedSecrets are the secret names whose deletion was confirmed (or that did not exist).
	DeletedSecrets []string
	// LeftoverSecrets are the secret names whose deletion failed.
	LeftoverSecrets []string
	// Failures are the failed rollback steps.
	Failures []ServiceAccountHandoffFailure
}

// ServiceAccountHandoffOutcome is the value-free result of CreateServiceAccountWithHandoff.
type ServiceAccountHandoffOutcome struct {
	// Step is the step that failed (a ServiceAccountHandoffStep constant), empty on success.
	Step string
	// FailedSecret is the secret name the failed step was about.
	FailedSecret string
	// SecretExists is true when the pre-check found FailedSecret.
	SecretExists bool
	// Status, Code and TraceID describe the failed request. Status is 0 when no answer arrived.
	Status  int
	Code    string
	TraceID string
	// Reason is a fixed, value-free phrase for failures without a status.
	Reason string
	// Written are the secret names this call wrote and has not confirmed deleted.
	Written []string
	// Rollback is set when a rollback ran.
	Rollback ServiceAccountHandoffRollback
	// ClientID is the client ID of the new service account from the create response (not a secret),
	// empty when the create request failed or Port returned no credentials. The client secret and the access
	// token are never part of the outcome.
	ClientID string
}

func (o *ServiceAccountHandoffOutcome) failedWith(step string, err error) {
	o.Step = step
	var apiErr *ServiceAccountError
	if errors.As(err, &apiErr) {
		o.Status, o.Code, o.TraceID = apiErr.Status, apiErr.Code, apiErr.TraceID
		return
	}
	o.Reason = "the request did not complete"
}

// ServiceAccountHandoffSecret is the metadata of an organization secret. Port never returns a secret's value.
type ServiceAccountHandoffSecret struct {
	SecretName  string
	Description string
	CreatedAt   string
	UpdatedAt   string
	// ValueReturned is true when the response carried a secretValue key. It is expected to be false.
	ValueReturned bool
}

// GetServiceAccountHandoffSecret reads the metadata of an organization secret. A missing secret is ErrNotFound.
func (c *Client) GetServiceAccountHandoffSecret(ctx context.Context, name string) (*ServiceAccountHandoffSecret, error) {
	raw, err := c.doServiceAccount(ctx, serviceAccountRequest{
		method: http.MethodGet, path: serviceAccountSecretsPath + "/" + url.PathEscape(name),
	})
	if err != nil {
		return nil, err
	}
	var env struct {
		Secret map[string]json.RawMessage `json:"secret"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Secret == nil {
		return nil, errors.New("decoding organization secret response: the response has no secret")
	}
	out := &ServiceAccountHandoffSecret{}
	text := func(key string) string {
		var s string
		_ = json.Unmarshal(env.Secret[key], &s)
		return s
	}
	out.SecretName = text("secretName")
	out.Description = text("description")
	out.CreatedAt = text("createdAt")
	out.UpdatedAt = text("updatedAt")
	_, out.ValueReturned = env.Secret["secretValue"]
	return out, nil
}

type serviceAccountSecretBody struct {
	SecretName  string `json:"secretName"`
	SecretValue string `json:"secretValue"`
	Description string `json:"description"`
}

// CreateServiceAccountHandoffSecret writes one organization secret. It never overwrites: Port's PATCH is not
// used.
func (c *Client) CreateServiceAccountHandoffSecret(ctx context.Context, name, value, description string) error {
	_, err := c.doServiceAccount(ctx, serviceAccountRequest{
		method: http.MethodPost, path: serviceAccountSecretsPath,
		body: serviceAccountSecretBody{SecretName: name, SecretValue: value, Description: description},
	})
	return err
}

// DeleteServiceAccountHandoffSecret deletes one organization secret. A missing secret is ErrNotFound.
func (c *Client) DeleteServiceAccountHandoffSecret(ctx context.Context, name string) error {
	_, err := c.doServiceAccount(ctx, serviceAccountRequest{
		method: http.MethodDelete, path: serviceAccountSecretsPath + "/" + url.PathEscape(name),
	})
	return err
}

// CreateServiceAccountWithHandoff creates a service account, writes its credentials to the organization secrets
// <secretBase>_client_id and <secretBase>_client_secret, and proves them with one access token request.
//
// Order: both secret names must be free (404), the entity is created (never retried), the two secrets are
// written (never retried after a 5xx), and the same pair requests an access token. On a failure after the
// entity exists the function rolls back on a context that survives cancellation: it deletes the secrets it
// attempted to write, disables the account, then deletes it. The returned entity may be nil. The error is
// ErrServiceAccountHandoff (outcome.Step says where), the create error itself when the create request failed,
// or the pre-check error. The outcome carries the client ID once the create response was decoded.
func (c *Client) CreateServiceAccountWithHandoff(ctx context.Context, body map[string]any, secretBase string) (*ServiceAccountEntity, *ServiceAccountHandoffOutcome, error) {
	outcome := &ServiceAccountHandoffOutcome{}
	identifier, _ := body["identifier"].(string)
	idName, secretName := ServiceAccountHandoffSecretNames(secretBase)
	names := []string{idName, secretName}

	// 1. Both secret names must be free: nothing is created when one exists.
	for _, name := range names {
		_, err := c.GetServiceAccountHandoffSecret(ctx, name)
		if err == nil {
			outcome.Step, outcome.FailedSecret, outcome.SecretExists = ServiceAccountHandoffStepPrecheck, name, true
			return nil, outcome, ErrServiceAccountHandoffSecretExists
		}
		if !errors.Is(err, ErrNotFound) {
			outcome.FailedSecret = name
			outcome.failedWith(ServiceAccountHandoffStepPrecheck, err)
			return nil, outcome, err
		}
	}

	// 2. Create the account. The response is decoded here and nowhere else with its credentials.
	raw, err := c.doServiceAccount(ctx, serviceAccountRequest{
		method: http.MethodPost, path: "/v1/blueprints/" + serviceAccountBlueprint + "/entities",
		query: url.Values{"upsert": {"false"}}, body: body, keepMessage: true,
	})
	if err != nil {
		outcome.Step = ServiceAccountHandoffStepCreate
		return nil, outcome, err
	}
	var created struct {
		Entity         *ServiceAccountEntity `json:"entity"`
		AdditionalData struct {
			Credentials struct {
				ClientID     string `json:"clientId"`
				ClientSecret string `json:"clientSecret"`
			} `json:"credentials"`
		} `json:"additionalData"`
	}
	decodeErr := json.Unmarshal(raw, &created)
	clientID, clientSecret := created.AdditionalData.Credentials.ClientID, created.AdditionalData.Credentials.ClientSecret
	entity := created.Entity
	created.AdditionalData.Credentials.ClientID, created.AdditionalData.Credentials.ClientSecret = "", ""
	outcome.ClientID = clientID

	var attempted []string
	fail := func(step string, cause error) (*ServiceAccountEntity, *ServiceAccountHandoffOutcome, error) {
		if cause != nil {
			outcome.failedWith(step, cause)
		} else {
			outcome.Step = step
		}
		outcome.Rollback = c.rollbackServiceAccountHandoff(ctx, identifier, attempted)
		outcome.Written = append([]string(nil), outcome.Rollback.LeftoverSecrets...)
		return entity, outcome, ErrServiceAccountHandoff
	}

	if decodeErr != nil || entity == nil {
		return fail(ServiceAccountHandoffStepDecode, nil)
	}
	if clientID == "" || clientSecret == "" {
		return fail(ServiceAccountHandoffStepMissingCredentials, nil)
	}

	// 3. Hand off the pair: two secrets, in order, each name once.
	for i, name := range names {
		value := clientID
		if i == 1 {
			value = clientSecret
		}
		attempted = append(attempted, name)
		if err := c.CreateServiceAccountHandoffSecret(ctx, name, value, serviceAccountHandoffDescribes); err != nil {
			outcome.FailedSecret = name
			return fail(ServiceAccountHandoffStepSecretWrite, err)
		}
	}

	// 4. Prove that the pair that was handed off obtains an access token.
	if err := c.serviceAccountTokenCheck(ctx, clientID, clientSecret); err != nil {
		return fail(ServiceAccountHandoffStepTokenCheck, err)
	}

	// 5. Discard: the pair goes out of scope. Only the entity and value-free names are returned.
	outcome.Written = names
	return entity, outcome, nil
}

// serviceAccountTokenCheck requests an access token with the new pair. It sends no Authorization header, and
// retries only 401 and 404 (the credentials may take a moment to be accepted) and 429. The error carries a
// status, a code and a trace id, never Port's message.
func (c *Client) serviceAccountTokenCheck(ctx context.Context, clientID, clientSecret string) error {
	payload, err := json.Marshal(map[string]string{"clientId": clientID, "clientSecret": clientSecret})
	if err != nil {
		return errors.New("encoding the token request failed")
	}
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/auth/access_token", bytes.NewReader(payload))
		if err != nil {
			return errors.New("creating the token request failed")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		resp, err := c.httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("calling Port API: %w", scrubTransportError(err))
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return errors.New("reading Port API response failed")
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			var tokenResp struct {
				AccessToken string `json:"accessToken"`
			}
			_ = json.Unmarshal(raw, &tokenResp)
			ok := tokenResp.AccessToken != ""
			tokenResp.AccessToken = ""
			if ok {
				return nil
			}
			apiErr := newServiceAccountError(resp.StatusCode, resp.Header, nil, false)
			apiErr.Code = "no_access_token"
			return apiErr
		}
		apiErr := newServiceAccountError(resp.StatusCode, resp.Header, raw, false)
		retryable := resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusTooManyRequests
		if !retryable || attempt >= serviceAccountMaxAttempts {
			return apiErr
		}
		if err := serviceAccountSleep(ctx, serviceAccountRetryDelay(resp.Header, attempt)); err != nil {
			return err
		}
	}
}

// rollbackServiceAccountHandoff undoes a failed hand-off after the account exists. All steps run, on a context
// that survives cancellation of the request: (r1) delete every secret it attempted to write, (r2) disable the
// account, (r3) delete the account when (r2) succeeded or found it gone.
func (c *Client) rollbackServiceAccountHandoff(ctx context.Context, identifier string, attempted []string) ServiceAccountHandoffRollback {
	rb := ServiceAccountHandoffRollback{Ran: true}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), serviceAccountHandoffRollbackTimeout)
	defer cancel()

	record := func(step string, err error) {
		f := ServiceAccountHandoffFailure{Step: step}
		var apiErr *ServiceAccountError
		if errors.As(err, &apiErr) {
			f.Status, f.Code, f.TraceID = apiErr.Status, apiErr.Code, apiErr.TraceID
		}
		rb.Failures = append(rb.Failures, f)
	}

	for _, name := range attempted {
		err := c.DeleteServiceAccountHandoffSecret(rctx, name)
		if err == nil || errors.Is(err, ErrNotFound) {
			rb.DeletedSecrets = append(rb.DeletedSecrets, name)
			continue
		}
		rb.LeftoverSecrets = append(rb.LeftoverSecrets, name)
		record("delete organization secret "+name, err)
	}

	err := c.DisableServiceAccount(rctx, identifier)
	switch {
	case err == nil:
		rb.AccountDisabled = true
	case errors.Is(err, ErrNotFound):
		rb.AccountGone = true
	default:
		record("disable the service account", err)
	}
	if !rb.AccountGone && rb.AccountDisabled {
		err := c.DeleteServiceAccount(rctx, identifier)
		if err == nil || errors.Is(err, ErrNotFound) {
			rb.AccountGone = true
		} else {
			record("delete the service account", err)
		}
	}
	return rb
}
