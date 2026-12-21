package rest

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/ikafly144/au_mod_installer/common/rest"
)

const roomVoiceRequestTimeout = 10 * time.Second

type clientImpl struct {
	BaseURL          string
	UserAgent        string
	HTTPClient       *http.Client
	roomVoiceTimeout time.Duration
}

func (c *clientImpl) effectiveRoomVoiceTimeout() time.Duration {
	if c.roomVoiceTimeout > 0 {
		return c.roomVoiceTimeout
	}
	return roomVoiceRequestTimeout
}

type encodedRequestBody struct {
	ContentType string
	Body        []byte
}

var _ Client = (*clientImpl)(nil)

type config func(*clientImpl)

func WithHTTPClient(httpClient *http.Client) config {
	return func(c *clientImpl) {
		c.HTTPClient = httpClient
	}
}

func NewClient(baseURL string, configs ...config) *clientImpl {
	client := &clientImpl{
		BaseURL:    baseURL,
		HTTPClient: &http.Client{},
	}
	for _, config := range configs {
		config(client)
	}
	return client
}

func (c *clientImpl) ServerBaseURL() string {
	return c.BaseURL
}

func (c *clientImpl) do(endpoint *rest.CompiledEndpoint, rqBody any, rsBody any, tries int) error {
	return c.doWithContext(context.Background(), endpoint, rqBody, rsBody, tries)
}

func (c *clientImpl) doWithTimeout(timeout time.Duration, endpoint *rest.CompiledEndpoint, rqBody any, rsBody any, tries int) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return c.doWithContext(ctx, endpoint, rqBody, rsBody, tries)
}

func (c *clientImpl) doWithContext(ctx context.Context, endpoint *rest.CompiledEndpoint, rqBody any, rsBody any, tries int) error {
	var (
		rawRequestBody []byte
		err            error
		contentType    string
	)
	if rqBody != nil {
		switch v := rqBody.(type) {
		case []byte:
			contentType = "application/octet-stream"
			rawRequestBody = v
		case encodedRequestBody:
			contentType = v.ContentType
			rawRequestBody = v.Body
		case *encodedRequestBody:
			if v != nil {
				contentType = v.ContentType
				rawRequestBody = v.Body
			}
		default:
			contentType = "application/json"
			if rawRequestBody, err = json.Marshal(rqBody); err != nil {
				return err
			}
		}
	}

	rq, err := http.NewRequestWithContext(ctx, endpoint.Endpoint.Method, c.BaseURL+endpoint.URL, bytes.NewReader(rawRequestBody))
	if err != nil {
		return err
	}

	rq.Header.Set("User-Agent", c.UserAgent)
	if contentType != "" {
		rq.Header.Set("Content-Type", contentType)
	}

	resp, err := c.HTTPClient.Do(rq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("request failed with status code %d", resp.StatusCode)
	}
	if rsBody != nil {
		switch v := rsBody.(type) {
		case *[]byte:
			var err error
			*v, err = io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
		default:
			if err := json.UnmarshalRead(resp.Body, rsBody); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *clientImpl) GetHealthStatus() (*rest.HealthStatus, error) {
	var status rest.HealthStatus
	err := c.do(rest.EndpointHealth.Compile(nil), nil, &status, 1)
	if err != nil {
		return nil, err
	}
	return &status, nil
}

func (c *clientImpl) GetVersionInfo() (*rest.VersionInfo, error) {
	var info rest.VersionInfo
	if err := c.do(rest.EndpointGetVersionInfo.Compile(nil), nil, &info, 1); err != nil {
		return nil, err
	}
	return &info, nil
}
