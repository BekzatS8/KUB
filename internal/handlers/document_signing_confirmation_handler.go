package handlers

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"turcompany/internal/services"
)

const (
	SignConfirmExpiredCode     = "EXPIRED"
	SignConfirmTooManyAttempts = "TOO_MANY_ATTEMPTS"
	SignConfirmInvalidCode     = "INVALID_CODE"
	SignConfirmNotFoundCode    = "NOT_FOUND"
	SignConfirmAlreadyUsedCode = "ALREADY_USED"
)

type DocumentSigningConfirmationHandler struct {
	Service            *services.DocumentSigningConfirmationService
	DocumentSvc        *services.DocumentService
	SignSessionService *services.SignSessionService
	FrontendBaseURL    string
}

func NewDocumentSigningConfirmationHandler(
	service *services.DocumentSigningConfirmationService,
	documentSvc *services.DocumentService,
	signSessionService *services.SignSessionService,
	frontendBaseURL string,
) *DocumentSigningConfirmationHandler {
	return &DocumentSigningConfirmationHandler{
		Service:            service,
		DocumentSvc:        documentSvc,
		SignSessionService: signSessionService,
		FrontendBaseURL:    strings.TrimRight(strings.TrimSpace(frontendBaseURL), "/"),
	}
}

func (h *DocumentSigningConfirmationHandler) StartSigning(c *gin.Context) {
	if h.Service == nil || h.DocumentSvc == nil {
		internalError(c, "Service unavailable")
		return
	}
	documentID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}
	var body struct {
		Channel        string `json:"channel"`
		ManualPhone    string `json:"manual_phone"`
		ManualEmail    string `json:"manual_email"`
		SignerFullName string `json:"signer_full_name"`
		SignerPosition string `json:"signer_position"`
	}
	if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
		badRequest(c, "Invalid request body")
		return
	}
	channel := strings.ToLower(strings.TrimSpace(body.Channel))
	if channel != "sms" && channel != "email" {
		badRequest(c, "channel must be one of: sms, email")
		return
	}
	userID, roleID := getUserAndRole(c)

	// Не-ревьюер (МОП/визовый/партнёр) не отправляет клиенту напрямую НЕодобренный
	// документ — заявка уходит админу/руководству в Ленту (pending_send_document).
	// Документ, который уже одобрили на проверке (approved), уходит клиенту сразу:
	// второе одобрение той же бумаги не нужно (голосовое 15.12.2026).
	// Решение принимается на СЕРВЕРЕ по роли из JWT и статусу документа.
	if !services.IsDocumentReviewerRole(roleID) {
		doc, gerr := h.DocumentSvc.GetDocument(documentID, userID, roleID)
		if gerr != nil {
			switch gerr.Error() {
			case "forbidden":
				forbidden(c, "Forbidden")
			case "not found":
				notFound(c, DocumentNotFound, "Document not found")
			default:
				internalError(c, "Failed to fetch document")
			}
			return
		}
		if doc == nil || doc.Status != "approved" {
			if aerr := h.DocumentSvc.RequestSendApproval(documentID, userID, channel, body.ManualPhone, body.ManualEmail, body.SignerFullName, body.SignerPosition); aerr != nil {
				internalError(c, "Не удалось отправить запрос на одобрение")
				return
			}
			c.JSON(http.StatusOK, gin.H{"status": "pending_approval"})
			return
		}
	}

	overrides := services.SignerOverrides{
		Email:    body.ManualEmail,
		Phone:    body.ManualPhone,
		FullName: body.SignerFullName,
		Position: body.SignerPosition,
	}
	var signer services.ResolvedSigner
	switch channel {
	case "sms":
		signer, err = h.DocumentSvc.ResolveSignerForSMS(documentID, userID, roleID, overrides)
	case "email":
		signer, err = h.DocumentSvc.ResolveSignerForEmail(documentID, userID, roleID, overrides)
	}
	if err != nil {
		switch err.Error() {
		case "forbidden":
			forbidden(c, "Forbidden")
			return
		case "not found":
			notFound(c, DocumentNotFound, "Document not found")
			return
		default:
			badRequest(c, err.Error())
			return
		}
	}
	result, err := h.Service.StartSigningByChannel(c.Request.Context(), channel, documentID, int64(userID), signer.Phone, signer.Email)
	if err != nil {
		handleSignConfirmError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "pending", "expires_at": result.Channels[0].ExpiresAt, "channel": channel})
}

func (h *DocumentSigningConfirmationHandler) StartSigningEmail(c *gin.Context) {
	if h.Service == nil || h.DocumentSvc == nil {
		internalError(c, "Service unavailable")
		return
	}
	documentID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}
	var body struct {
		Email          string `json:"email"`
		SignerFullName string `json:"signer_full_name"`
		SignerPosition string `json:"signer_position"`
		SignerPhone    string `json:"signer_phone"`
	}
	if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
		badRequest(c, "Invalid request body")
		return
	}
	userID, roleID := getUserAndRole(c)
	if _, err := h.DocumentSvc.GetDocument(documentID, userID, roleID); err != nil {
		switch err.Error() {
		case "forbidden":
			forbidden(c, "Forbidden")
			return
		case "not found":
			notFound(c, DocumentNotFound, "Document not found")
			return
		}
		internalError(c, "Failed to fetch document")
		return
	}

	signer, err := h.DocumentSvc.ResolveSignerForEmail(documentID, userID, roleID, services.SignerOverrides{
		Email:    body.Email,
		FullName: body.SignerFullName,
		Position: body.SignerPosition,
		Phone:    body.SignerPhone,
	})
	if err != nil {
		switch err.Error() {
		case "forbidden":
			forbidden(c, "Forbidden")
			return
		case "not found":
			notFound(c, DocumentNotFound, "Document not found")
			return
		default:
			badRequest(c, err.Error())
			return
		}
	}
	result, err := h.Service.StartSigning(c.Request.Context(), documentID, int64(userID), signer.Email)
	if err != nil {
		requestID := requestIDFromContext(c)
		wrapped := fmt.Errorf("start signing: %w", err)
		log.Printf("[sign][confirm][start][error] doc=%d email=%s user=%d role=%d request_id=%s err=%v",
			documentID, signer.Email, userID, roleID, requestID, wrapped)
		handleSignConfirmError(c, err)
		return
	}
	expiresAt := result.Channels[0].ExpiresAt
	c.JSON(http.StatusOK, gin.H{
		"status":     "pending",
		"expires_at": expiresAt,
	})
}

func (h *DocumentSigningConfirmationHandler) StartSigningSMS(c *gin.Context) {
	if h.Service == nil || h.DocumentSvc == nil {
		internalError(c, "Service unavailable")
		return
	}
	documentID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}
	var body struct {
		Phone          string `json:"phone"`
		SignerFullName string `json:"signer_full_name"`
		SignerPosition string `json:"signer_position"`
		SignerEmail    string `json:"signer_email"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "Invalid request body")
		return
	}
	userID, roleID := getUserAndRole(c)
	signer, err := h.DocumentSvc.ResolveSignerForSMS(documentID, userID, roleID, services.SignerOverrides{
		Email:    body.SignerEmail,
		FullName: body.SignerFullName,
		Position: body.SignerPosition,
		Phone:    body.Phone,
	})
	if err != nil {
		badRequest(c, err.Error())
		return
	}
	result, err := h.Service.StartSigningBySMS(c.Request.Context(), documentID, int64(userID), signer.Phone, signer.Email)
	if err != nil {
		handleSignConfirmError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "pending", "expires_at": result.Channels[0].ExpiresAt})
}

func (h *DocumentSigningConfirmationHandler) ContactOptions(c *gin.Context) {
	if h.DocumentSvc == nil {
		internalError(c, "Service unavailable")
		return
	}
	documentID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}
	userID, roleID := getUserAndRole(c)
	options, err := h.DocumentSvc.GetSigningContactOptions(documentID, userID, roleID)
	if err != nil {
		switch err.Error() {
		case "forbidden":
			forbidden(c, "Forbidden")
			return
		case "not found":
			notFound(c, DocumentNotFound, "Document not found")
			return
		default:
			internalError(c, "Failed to resolve contact options")
			return
		}
	}
	response := gin.H{
		"document_id":        options.DocumentID,
		"client_id":          options.ClientID,
		"default_phone":      options.DefaultPhone,
		"default_email":      options.DefaultEmail,
		"resolved_full_name": options.ResolvedFullName,
		"resolved_position":  options.ResolvedPosition,
		"available_channels": options.AvailableChannels,
	}
	if options.PreferredChannel != "" {
		response["preferred_channel"] = options.PreferredChannel
	}
	c.JSON(http.StatusOK, response)
}

type emailConfirmRequest struct {
	Token                  string `json:"token" binding:"required"`
	Code                   string `json:"code" binding:"required"`
	AgreeTerms             bool   `json:"agree_terms"`
	ConfirmDocumentRead    bool   `json:"confirm_document_read"`
	AgreementTextVersion   string `json:"agreement_text_version"`
	DocumentHashFromClient string `json:"document_hash_from_client"`
}

func (h *DocumentSigningConfirmationHandler) ConfirmByEmailCode(c *gin.Context) {
	if h.Service == nil {
		internalError(c, "Service unavailable")
		return
	}
	requestID := requestIDFromContext(c)
	ip := c.ClientIP()
	userAgent := c.GetHeader("User-Agent")
	userID, roleID := getUserAndRole(c)
	documentID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		log.Printf("[sign][confirm][email][request][invalid_doc_id] raw_id=%q request_id=%s user=%d role=%d ip=%s ua=%q",
			c.Param("id"), requestID, userID, roleID, ip, userAgent)
		badRequest(c, "Invalid id")
		return
	}
	var body emailConfirmRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		log.Printf("[sign][confirm][email][request][invalid_body] doc=%d request_id=%s user=%d role=%d ip=%s ua=%q err=%v",
			documentID, requestID, userID, roleID, ip, userAgent, fmt.Errorf("bind json: %w", err))
		badRequest(c, "Invalid request body")
		return
	}
	if !body.AgreeTerms || !body.ConfirmDocumentRead {
		badRequest(c, "Document review and agreement are required")
		return
	}
	if strings.TrimSpace(body.AgreementTextVersion) == "" {
		badRequest(c, "Agreement text version is required")
		return
	}
	if strings.TrimSpace(body.DocumentHashFromClient) == "" {
		badRequest(c, "Document hash is required")
		return
	}
	token := services.NormalizeEmailConfirmTokenForLog(body.Token)
	tokenPrefix := redactPrefix(token, 8)
	tokenHashPrefix := redactPrefix(services.HashEmailConfirmTokenForLog(token, h.Service.TokenPepperForLog()), 8)
	codeLen := len(strings.TrimSpace(body.Code))
	log.Printf("[sign][confirm][email][request] doc=%d token_prefix=%s token_hash_prefix=%s code_len=%d request_id=%s user=%d role=%d ip=%s ua=%q",
		documentID, tokenPrefix, tokenHashPrefix, codeLen, requestID, userID, roleID, ip, userAgent)

	status, signerEmail, docHash, confirmation, err := h.Service.ConfirmByEmailToken(
		c.Request.Context(),
		documentID,
		body.Token,
		body.Code,
		body.DocumentHashFromClient,
		body.AgreementTextVersion,
		ip,
		userAgent,
	)
	if err != nil {
		attempts := -1
		expiresAt := time.Time{}
		loggedDocID := documentID
		if confirmation != nil {
			loggedDocID = confirmation.DocumentID
			attempts = confirmation.Attempts
			expiresAt = confirmation.ExpiresAt
		}
		wrapped := fmt.Errorf("confirm signing by email token: %w", err)
		log.Printf("[sign][confirm][email][error] doc=%d token_prefix=%s token_hash_prefix=%s code_len=%d attempts=%d expires_at=%s user=%d role=%d request_id=%s ip=%s ua=%q err=%v",
			loggedDocID, tokenPrefix, tokenHashPrefix, codeLen, attempts, expiresAt.UTC().Format(time.RFC3339Nano), userID, roleID, requestID, ip, userAgent, wrapped)
		handleSignConfirmError(c, err)
		return
	}
	agreementMeta := map[string]any{
		"agree_terms":            true,
		"confirm_document_read":  true,
		"agreement_text_version": strings.TrimSpace(body.AgreementTextVersion),
		"agreed_at":              time.Now().UTC().Format(time.RFC3339Nano),
		"agreed_ip":              ip,
		"agreed_user_agent":      userAgent,
	}
	if confirmation != nil {
		if err := h.Service.UpdateConfirmationMeta(c.Request.Context(), confirmation.ID, agreementMeta); err != nil {
			log.Printf("[sign][confirm][email][meta_update][error] doc=%d token_prefix=%s token_hash_prefix=%s request_id=%s user=%d role=%d ip=%s ua=%q err=%v",
				documentID, tokenPrefix, tokenHashPrefix, requestID, userID, roleID, ip, userAgent, fmt.Errorf("update agreement meta: %w", err))
			internalError(c, "Failed to persist agreement")
			return
		}
	}
	if h.SignSessionService == nil {
		internalError(c, "Service unavailable")
		return
	}
	token, session, err := h.SignSessionService.CreateEmailSession(c.Request.Context(), documentID, signerEmail, docHash)
	if err != nil {
		log.Printf("[sign][confirm][email][session_create][error] doc=%d token_prefix=%s token_hash_prefix=%s request_id=%s user=%d role=%d ip=%s ua=%q err=%v",
			documentID, tokenPrefix, tokenHashPrefix, requestID, userID, roleID, ip, userAgent, fmt.Errorf("create email session: %w", err))
		handleSignSessionCreateError(c, err)
		return
	}
	signURL := buildSignSessionURL(c, session.ID, token)
	log.Printf("[sign][confirm][email][success] doc=%d token_prefix=%s token_hash_prefix=%s status=%s session_id=%d request_id=%s user=%d role=%d ip=%s ua=%q",
		documentID, tokenPrefix, tokenHashPrefix, status, session.ID, requestID, userID, roleID, ip, userAgent)
	c.JSON(http.StatusOK, gin.H{
		"status":        status,
		"email_token":   services.NormalizeEmailConfirmTokenForLog(body.Token),
		"session_id":    session.ID,
		"session_token": token,
		"sign_url":      signURL,
		"expires_at":    session.ExpiresAt,
	})
}

func buildSignSessionURL(c *gin.Context, sessionID int64, token string) string {
	if c == nil {
		return ""
	}
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	if forwarded := strings.TrimSpace(c.GetHeader("X-Forwarded-Proto")); forwarded != "" {
		scheme = forwarded
	}
	host := strings.TrimSpace(c.Request.Host)
	if host == "" {
		return ""
	}
	queryToken := url.QueryEscape(token)
	return fmt.Sprintf("%s://%s/api/v1/sign/sessions/id/%d/page?token=%s", scheme, host, sessionID, queryToken)
}

func handleSignSessionCreateError(c *gin.Context, err error) {
	if err == nil {
		internalError(c, "Failed to create sign session")
		return
	}
	switch {
	case errors.Is(err, services.ErrSignSessionInvalidEmail):
		badRequest(c, "Invalid email")
	case errors.Is(err, services.ErrSignSessionAlreadySigned):
		conflict(c, ValidationFailed, "Document already signed by this email")
	case errors.Is(err, services.ErrSignSessionInvalidStatus):
		conflict(c, InvalidStatusCode, "Invalid status")
	case errors.Is(err, services.ErrSignSessionDocNotFound):
		notFound(c, DocumentNotFound, "Document not found")
	default:
		wrapped := fmt.Errorf("create sign session: %w", err)
		log.Printf("[sign][session][create][error] err=%v", wrapped)
		internalError(c, "Failed to create sign session")
	}
}

func (h *DocumentSigningConfirmationHandler) VerifyEmailToken(c *gin.Context) {
	if h.Service == nil {
		internalError(c, "Service unavailable")
		return
	}
	requestID := requestIDFromContext(c)
	ip := c.ClientIP()
	userAgent := c.GetHeader("User-Agent")
	userID, roleID := getUserAndRole(c)
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		log.Printf("[sign][confirm][email][validate][request][missing_token] request_id=%s user=%d role=%d ip=%s ua=%q",
			requestID, userID, roleID, ip, userAgent)
		badRequest(c, "Token required")
		return
	}
	normalized := services.NormalizeEmailConfirmTokenForLog(token)
	tokenPrefix := redactPrefix(normalized, 8)
	tokenHashPrefix := redactPrefix(services.HashEmailConfirmTokenForLog(normalized, h.Service.TokenPepperForLog()), 8)

	if shouldRedirectSignVerifyToFrontend(c) {
		if target, err := h.buildFrontendVerifyURL(token); err == nil && target != "" {
			c.Redirect(http.StatusFound, target)
			return
		}
	}

	log.Printf("[sign][confirm][email][validate][request] token_prefix=%s token_hash_prefix=%s request_id=%s user=%d role=%d ip=%s ua=%q",
		tokenPrefix, tokenHashPrefix, requestID, userID, roleID, ip, userAgent)

	payload, err := h.Service.ValidateEmailToken(c.Request.Context(), token, ip, userAgent)
	if err != nil {
		confirmation, lookupErr := h.Service.LookupEmailConfirmationByToken(c.Request.Context(), token)
		if lookupErr != nil {
			log.Printf("[sign][confirm][email][validate][lookup][error] token_prefix=%s request_id=%s err=%v",
				tokenPrefix, requestID, fmt.Errorf("lookup email confirmation by token: %w", lookupErr))
		}
		attempts := -1
		expiresAt := time.Time{}
		docID := int64(0)
		if confirmation != nil {
			docID = confirmation.DocumentID
			attempts = confirmation.Attempts
			expiresAt = confirmation.ExpiresAt
		}
		wrapped := fmt.Errorf("validate signing email token: %w", err)
		log.Printf("[sign][confirm][email][validate][error] doc=%d token_prefix=%s token_hash_prefix=%s code_len=%d attempts=%d expires_at=%s user=%d role=%d request_id=%s ip=%s ua=%q err=%v",
			docID, tokenPrefix, tokenHashPrefix, 0, attempts, expiresAt.UTC().Format(time.RFC3339Nano), userID, roleID, requestID, ip, userAgent, wrapped)
		handleSignConfirmError(c, err)
		return
	}
	payload.Document.PreviewURL = fmt.Sprintf("/api/v1/sign/email/preview?token=%s", url.QueryEscape(token))
	log.Printf("[sign][confirm][email][validate][success] doc=%d token_prefix=%s token_hash_prefix=%s status=%s request_id=%s user=%d role=%d ip=%s ua=%q",
		payload.Document.ID, tokenPrefix, tokenHashPrefix, payload.Document.Status, requestID, userID, roleID, ip, userAgent)
	c.JSON(http.StatusOK, payload)
}

func (h *DocumentSigningConfirmationHandler) PreviewByEmailToken(c *gin.Context) {
	if h.Service == nil {
		internalError(c, "Service unavailable")
		return
	}
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		badRequest(c, "Token required")
		return
	}
	preview, err := h.Service.PrepareEmailDocumentPreview(c.Request.Context(), token)
	if err != nil {
		handleSignConfirmError(c, err)
		return
	}
	if err := h.Service.RecordEmailPreviewOpened(c.Request.Context(), preview, c.ClientIP(), c.GetHeader("User-Agent")); err != nil {
		log.Printf("[sign][confirm][email][preview][meta_update][warn] doc=%d err=%v", preview.DocumentID, fmt.Errorf("record preview open: %w", err))
	}
	contentType := strings.TrimSpace(preview.ContentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	fileName := strings.TrimSpace(preview.FileName)
	if fileName == "" {
		fileName = "document"
	}
	h.streamPreview(c, preview, contentType, fileName)
}

func (h *DocumentSigningConfirmationHandler) PreviewBySMSToken(c *gin.Context) {
	if h.Service == nil {
		internalError(c, "Service unavailable")
		return
	}
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		badRequest(c, "Token required")
		return
	}
	preview, err := h.Service.PrepareSMSDocumentPreview(c.Request.Context(), token)
	if err != nil {
		handleSignConfirmError(c, err)
		return
	}
	_ = h.Service.RecordSMSPreviewOpened(c.Request.Context(), preview, c.ClientIP(), c.GetHeader("User-Agent"))
	contentType := strings.TrimSpace(preview.ContentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	fileName := strings.TrimSpace(preview.FileName)
	if fileName == "" {
		fileName = "document"
	}
	h.streamPreview(c, preview, contentType, fileName)
}

// streamPreview отдаёт документ клиенту: из объектного хранилища (S3) или с
// локального диска — тем же способом, что и обычная отдача документов.
func (h *DocumentSigningConfirmationHandler) streamPreview(c *gin.Context, preview *services.EmailDocumentPreview, contentType, fileName string) {
	reader, err := h.Service.OpenDocument(preview)
	if err != nil {
		log.Printf("[sign][confirm][preview][open][error] doc=%d err=%v", preview.DocumentID, err)
		internalError(c, "Failed to open document")
		return
	}
	defer reader.Close()
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, fileName))
	http.ServeContent(c.Writer, c.Request, fileName, time.Time{}, reader)
}

func (h *DocumentSigningConfirmationHandler) VerifySMSToken(c *gin.Context) {
	if h.Service == nil {
		internalError(c, "Service unavailable")
		return
	}
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		badRequest(c, "Token required")
		return
	}
	payload, err := h.Service.ValidateSMSToken(c.Request.Context(), token, c.ClientIP(), c.GetHeader("User-Agent"))
	if err != nil {
		handleSignConfirmError(c, err)
		return
	}
	payload.Document.PreviewURL = fmt.Sprintf("/api/v1/sign/sms/preview?token=%s", url.QueryEscape(token))
	c.JSON(http.StatusOK, payload)
}

func (h *DocumentSigningConfirmationHandler) ConfirmBySMSCode(c *gin.Context) {
	if h.Service == nil || h.SignSessionService == nil {
		internalError(c, "Service unavailable")
		return
	}
	var body emailConfirmRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "Invalid request body")
		return
	}
	documentID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}
	status, signerIdentity, docHash, confirmation, err := h.Service.ConfirmBySMSToken(
		c.Request.Context(), documentID, body.Token, body.Code, body.DocumentHashFromClient, body.AgreementTextVersion, c.ClientIP(), c.GetHeader("User-Agent"),
	)
	if err != nil {
		handleSignConfirmError(c, err)
		return
	}
	if confirmation != nil {
		_ = h.Service.UpdateConfirmationMeta(c.Request.Context(), confirmation.ID, map[string]any{
			"agree_terms":            body.AgreeTerms,
			"confirm_document_read":  body.ConfirmDocumentRead,
			"agreement_text_version": strings.TrimSpace(body.AgreementTextVersion),
			"agreed_at":              time.Now().UTC().Format(time.RFC3339Nano),
			"agreed_ip":              c.ClientIP(),
			"agreed_user_agent":      c.GetHeader("User-Agent"),
		})
	}
	sessionToken, session, err := h.SignSessionService.CreateConfirmedSession(c.Request.Context(), documentID, signerIdentity, docHash)
	if err != nil {
		handleSignSessionCreateError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"status":        status,
		"session_id":    session.ID,
		"session_token": sessionToken,
		"sign_url":      buildSignSessionURL(c, session.ID, sessionToken),
		"expires_at":    session.ExpiresAt,
	})
}

func shouldRedirectSignVerifyToFrontend(c *gin.Context) bool {
	if c == nil || c.Request == nil || strings.HasPrefix(c.FullPath(), "/api/") {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(c.Query("format")), "json") {
		return false
	}
	accept := strings.ToLower(strings.TrimSpace(c.GetHeader("Accept")))
	return strings.Contains(accept, "text/html") || accept == "" || accept == "*/*"
}

func (h *DocumentSigningConfirmationHandler) buildFrontendVerifyURL(token string) (string, error) {
	if strings.TrimSpace(h.FrontendBaseURL) == "" {
		return "", errors.New("frontend base url is empty")
	}
	base, err := url.Parse(h.FrontendBaseURL)
	if err != nil {
		return "", err
	}
	base.Path = strings.TrimRight(base.Path, "/") + "/sign/email/verify"
	query := base.Query()
	query.Set("token", token)
	base.RawQuery = query.Encode()
	return base.String(), nil
}

func (h *DocumentSigningConfirmationHandler) Status(c *gin.Context) {
	if h.Service == nil || h.DocumentSvc == nil {
		internalError(c, "Service unavailable")
		return
	}
	documentID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		badRequest(c, "Invalid id")
		return
	}
	userID, roleID := getUserAndRole(c)
	doc, err := h.DocumentSvc.GetDocument(documentID, userID, roleID)
	if err != nil {
		switch err.Error() {
		case "forbidden":
			forbidden(c, "Forbidden")
			return
		case "not found":
			notFound(c, DocumentNotFound, "Document not found")
			return
		}
		internalError(c, "Failed to fetch document")
		return
	}

	channels, err := h.Service.GetStatus(c.Request.Context(), documentID, int64(userID))
	if err != nil {
		internalError(c, "Failed to fetch status")
		return
	}
	var emailStatus *services.SigningChannelStatus
	for _, channel := range channels {
		if channel.Channel == "email" {
			copy := channel
			emailStatus = &copy
			break
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"document": gin.H{
			"id":     doc.ID,
			"status": doc.Status,
		},
		"status":      statusOrDefault(emailStatus, "expired"),
		"expires_at":  expiresAtOrZero(emailStatus),
		"approved_at": approvedAtOrNil(emailStatus),
		"channels":    channels,
		"email_confirmation_audit": func() any {
			audit, auditErr := h.Service.GetEmailConfirmationAudit(c.Request.Context(), documentID, int64(userID))
			if auditErr != nil || audit == nil {
				return nil
			}
			if doc.SignedAt != nil {
				audit["signed_at"] = doc.SignedAt.UTC().Format(time.RFC3339Nano)
			}
			if val := strings.TrimSpace(doc.SignIP); val != "" {
				audit["signed_ip"] = val
			}
			if val := strings.TrimSpace(doc.SignUserAgent); val != "" {
				audit["signed_user_agent"] = val
			}
			return audit
		}(),
		"sms_confirmation_audit": func() any {
			audit, auditErr := h.Service.GetSMSConfirmationAudit(c.Request.Context(), documentID, int64(userID))
			if auditErr != nil || audit == nil {
				return nil
			}
			return audit
		}(),
	})
}

func (h *DocumentSigningConfirmationHandler) DebugLatest(c *gin.Context) {
	if gin.Mode() == gin.ReleaseMode {
		notFound(c, DocumentNotFound, "Not found")
		return
	}
	if h.Service == nil || !h.Service.DebugEnabled() {
		notFound(c, DocumentNotFound, "Not found")
		return
	}
	debugKey := h.Service.DebugKey()
	if debugKey != "" && c.GetHeader("X-Debug-Key") != debugKey {
		forbidden(c, "Forbidden")
		return
	}
	documentID, err := strconv.ParseInt(c.Query("document_id"), 10, 64)
	if err != nil {
		badRequest(c, "Invalid document_id")
		return
	}
	userID, _ := getUserAndRole(c)
	info, ok := h.Service.DebugLatest(documentID, int64(userID))
	if !ok {
		notFound(c, DocumentNotFound, "Not found")
		return
	}
	c.JSON(http.StatusOK, info)
}

func handleSignConfirmError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, services.ErrSignConfirmExpired):
		writeError(c, http.StatusGone, SignConfirmExpiredCode, "Expired")
	case errors.Is(err, services.ErrSignConfirmTooManyTries):
		writeError(c, http.StatusTooManyRequests, SignConfirmTooManyAttempts, "Too many attempts")
	case errors.Is(err, services.ErrSignConfirmAlreadyUsed):
		writeError(c, http.StatusConflict, SignConfirmAlreadyUsedCode, "Already used")
	case errors.Is(err, services.ErrSignConfirmInvalidCode):
		writeError(c, http.StatusBadRequest, SignConfirmInvalidCode, "Invalid code")
	case errors.Is(err, services.ErrSignConfirmHashRequired):
		writeError(c, http.StatusBadRequest, BadRequestCode, "Document hash is required")
	case errors.Is(err, services.ErrSignConfirmAgreementVersionRequired):
		writeError(c, http.StatusBadRequest, BadRequestCode, "Agreement text version is required")
	case errors.Is(err, services.ErrSignConfirmAgreementVersionMismatch):
		writeError(c, http.StatusConflict, ValidationFailed, "Agreement text version mismatch. Please reopen the document before signing")
	case errors.Is(err, services.ErrSignConfirmDocMismatch):
		writeError(c, http.StatusConflict, ValidationFailed, "Document version mismatch. Please reopen the document before signing")
	case errors.Is(err, services.ErrSMSInvalidPhone):
		writeError(c, http.StatusBadRequest, BadRequestCode, "Invalid SMS recipient phone")
	case errors.Is(err, services.ErrSMSEmptyText):
		writeError(c, http.StatusBadRequest, BadRequestCode, "SMS text is empty")
	case errors.Is(err, services.ErrSMSSendDisabled):
		writeError(c, http.StatusServiceUnavailable, InternalErrorCode, "SMS delivery is disabled")
	case errors.Is(err, services.ErrSMSAPIKeyMissing):
		writeError(c, http.StatusServiceUnavailable, InternalErrorCode, "SMS provider is not configured")
	case errors.Is(err, services.ErrSMSTimeout):
		writeError(c, http.StatusGatewayTimeout, InternalErrorCode, "SMS provider timeout")
	case errors.Is(err, services.ErrSMSRecipientRejected):
		writeError(c, http.StatusBadRequest, BadRequestCode, services.SMSRecipientRejectedText)
	case errors.Is(err, services.ErrSMSProviderFailure), errors.Is(err, services.ErrSMSSendFailed):
		writeError(c, http.StatusBadGateway, InternalErrorCode, "SMS provider error")
	case errors.Is(err, services.ErrSignConfirmInvalidToken):
		writeError(c, http.StatusNotFound, SignConfirmNotFoundCode, "Not found")
	case errors.Is(err, services.ErrSignConfirmNotFound):
		writeError(c, http.StatusNotFound, SignConfirmNotFoundCode, "Not found")
	default:
		wrapped := fmt.Errorf("confirm signing: %w", err)
		log.Printf("[sign][confirm][error] err=%v", wrapped)
		internalError(c, "Failed to confirm signing")
	}
}

func mapErrorCode(err error) string {
	switch {
	case errors.Is(err, services.ErrSignConfirmExpired):
		return SignConfirmExpiredCode
	case errors.Is(err, services.ErrSignConfirmTooManyTries):
		return SignConfirmTooManyAttempts
	case errors.Is(err, services.ErrSignConfirmInvalidCode), errors.Is(err, services.ErrSignConfirmInvalidToken):
		return SignConfirmInvalidCode
	case errors.Is(err, services.ErrSignConfirmNotFound):
		return SignConfirmNotFoundCode
	default:
		return SignConfirmNotFoundCode
	}
}

func statusOrDefault(status *services.SigningChannelStatus, fallback string) string {
	if status == nil || status.Status == "" {
		return fallback
	}
	return status.Status
}

func expiresAtOrZero(status *services.SigningChannelStatus) time.Time {
	if status == nil {
		return time.Time{}
	}
	return status.ExpiresAt
}

func approvedAtOrNil(status *services.SigningChannelStatus) *time.Time {
	if status == nil {
		return nil
	}
	return status.ApprovedAt
}
