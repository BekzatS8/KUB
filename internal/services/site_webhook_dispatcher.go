package services

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"turcompany/internal/repositories"
)

// SiteWebhookDispatcher отправляет события сайту (интеграция kubvisa.kz):
// POST на адрес вебхука с подписью HMAC-SHA256 от "<X-Timestamp>.<тело>".
// Неудачные отправки повторяются через 1 мин, 5 мин, 15 мин, 1 ч, 6 ч, 24 ч.
// События старше трёх суток вебхуком не шлются — сайт заберёт их запросом
// GET /site/v1/events.
type SiteWebhookDispatcher struct {
	repo     *repositories.SiteIntegrationRepository
	client   *http.Client
	interval time.Duration
}

var siteRetryDelays = []time.Duration{
	time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour,
}

const siteEventMaxAge = 72 * time.Hour

func NewSiteWebhookDispatcher(repo *repositories.SiteIntegrationRepository) *SiteWebhookDispatcher {
	return &SiteWebhookDispatcher{
		repo:     repo,
		client:   &http.Client{Timeout: 10 * time.Second},
		interval: 15 * time.Second,
	}
}

// Run крутится до отмены ctx.
func (d *SiteWebhookDispatcher) Run(ctx context.Context) {
	t := time.NewTicker(d.interval)
	defer t.Stop()
	for {
		d.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (d *SiteWebhookDispatcher) tick(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("integration=site operation=webhook_tick status=panic err=%v", r)
		}
	}()
	s, err := d.repo.LoadSettings(ctx)
	if err != nil || s.WebhookURL == "" || s.WebhookSecret == "" {
		return
	}
	events, err := d.repo.DueDeliveries(ctx, siteEventMaxAge, 50)
	if err != nil {
		log.Printf("integration=site operation=webhook_due status=failed err=%v", err)
		return
	}
	for _, e := range events {
		body, err := e.Body()
		if err != nil {
			_ = d.repo.MarkFailed(ctx, e.ID, nil, "bad payload: "+err.Error())
			continue
		}
		status, err := d.Send(ctx, s.WebhookURL, s.WebhookSecret, e.EventID(), body)
		if err == nil {
			if merr := d.repo.MarkDelivered(ctx, e.ID); merr != nil {
				log.Printf("integration=site operation=webhook_mark event=%d err=%v", e.ID, merr)
			}
			continue
		}
		var next *time.Time
		if e.Attempts < len(siteRetryDelays) {
			t := time.Now().Add(siteRetryDelays[e.Attempts])
			next = &t
		}
		log.Printf("integration=site operation=webhook_send status=failed event=%d type=%s http=%d attempt=%d err=%v",
			e.ID, e.Type, status, e.Attempts+1, err)
		_ = d.repo.MarkFailed(ctx, e.ID, next, err.Error())
	}
}

// SiteSignature — значение X-Signature для тела и метки времени.
func SiteSignature(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// Send отправляет одно событие; успех — ответ 2xx.
func (d *SiteWebhookDispatcher) Send(ctx context.Context, url, secret, eventID string, body []byte) (int, error) {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "KUB-CRM-Webhook/1.0")
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Signature", SiteSignature(secret, ts, body))
	req.Header.Set("X-Event-Id", eventID)
	resp, err := d.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return resp.StatusCode, nil
}
