package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"turcompany/internal/authz"
	"turcompany/internal/models"
	"turcompany/internal/repositories"
	"turcompany/internal/services"
)

type clientService interface {
	Create(c *models.Client, userID, roleID int) (int64, error)
	Update(c *models.Client, userID, roleID int) error
	Delete(id int, userID, roleID int) error
	ArchiveClient(id, userID, roleID int, reason string) error
	UnarchiveClient(id, userID, roleID int) error
	Patch(id int, updates map[string]any, userID, roleID int) (*models.Client, error)
	GetByID(id int, userID, roleID int) (*models.Client, error)
	GetByIDWithArchiveScope(id int, userID, roleID int, scope repositories.ArchiveScope) (*models.Client, error)
	ListForRole(userID, roleID, limit, offset int, filter repositories.ClientListFilter, scope repositories.ArchiveScope) ([]*models.Client, error)
	ListMineWithArchiveScope(userID, limit, offset int, filter repositories.ClientListFilter, scope repositories.ArchiveScope) ([]*models.Client, error)
	ListIndividualsForRole(userID, roleID, limit, offset int, filter repositories.ClientListFilter, scope repositories.ArchiveScope) ([]*models.Client, error)
	ListCompaniesForRole(userID, roleID, limit, offset int, filter repositories.ClientListFilter, scope repositories.ArchiveScope) ([]*models.Client, error)
	GetMissingYellow(ctx context.Context, clientID, userID, roleID int) ([]string, error)
	GetProfile(ctx context.Context, clientID, userID, roleID int) (*services.ClientProfilePayload, error)
}

type clientPaginationService interface {
	ListForRoleWithTotal(userID, roleID, limit, offset int, filter repositories.ClientListFilter, scope repositories.ArchiveScope) ([]*models.Client, int, error)
	ListMineWithArchiveScopeAndTotal(userID, limit, offset int, filter repositories.ClientListFilter, scope repositories.ArchiveScope) ([]*models.Client, int, error)
	ListIndividualsForRoleWithTotal(userID, roleID, limit, offset int, filter repositories.ClientListFilter, scope repositories.ArchiveScope) ([]*models.Client, int, error)
	ListCompaniesForRoleWithTotal(userID, roleID, limit, offset int, filter repositories.ClientListFilter, scope repositories.ArchiveScope) ([]*models.Client, int, error)
}

type ClientHandler struct {
	Service clientService
}

type createClientRequest struct {
	Name       string `json:"name"`
	LastName   string `json:"last_name"`
	FirstName  string `json:"first_name"`
	MiddleName string `json:"middle_name"`
	BinIin     string `json:"bin_iin"`
	IIN        string `json:"iin"`

	IDNumber         string `json:"id_number"`
	PassportIdentity string `json:"passport_identity"` // единое поле (серия и номер)
	PassportSeries   string `json:"passport_series"`   // deprecated: используйте passport_identity
	PassportNumber   string `json:"passport_number"`   // deprecated: используйте passport_identity

	Phone               string `json:"phone"`
	Email               string `json:"email"`
	Address             string `json:"address"`
	RegistrationAddress string `json:"registration_address"`
	ActualAddress       string `json:"actual_address"`

	Country                 string `json:"country"`
	TripPurpose             string `json:"trip_purpose"`
	BirthDate               string `json:"birth_date"`
	BirthPlace              string `json:"birth_place"`
	Citizenship             string `json:"citizenship"`
	Sex                     string `json:"sex"`
	MaritalStatus           string `json:"marital_status"`
	PassportIssueDate       string `json:"passport_issue_date"`
	PassportExpireDate      string `json:"passport_expire_date"`
	DriverLicenseIssueDate  string `json:"driver_license_issue_date"`
	DriverLicenseExpireDate string `json:"driver_license_expire_date"`
	IDIssueDate             string `json:"id_issue_date"`
	IDExpireDate            string `json:"id_expire_date"`

	PreviousLastName            string          `json:"previous_last_name"`
	SpouseName                  string          `json:"spouse_name"`
	SpouseContacts              string          `json:"spouse_contacts"`
	HasChildren                 *bool           `json:"has_children"`
	ChildrenList                json.RawMessage `json:"children_list"`
	Education                   string          `json:"education"`
	EducationLevel              string          `json:"education_level"`
	Job                         string          `json:"job"`
	TripsLast5Years             string          `json:"trips_last5_years"`
	RelativesInDestination      string          `json:"relatives_in_destination"`
	TrustedPerson               string          `json:"trusted_person"`
	Specialty                   string          `json:"specialty"`
	TrustedPersonPhone          string          `json:"trusted_person_phone"`
	DriverLicenseNumber         string          `json:"driver_license_number"`
	EducationInstitutionName    string          `json:"education_institution_name"`
	EducationInstitutionAddress string          `json:"education_institution_address"`
	Position                    string          `json:"position"`
	VisasReceived               string          `json:"visas_received"`
	VisaRefusals                string          `json:"visa_refusals"`
	Height                      *int16          `json:"height"`
	Weight                      *int16          `json:"weight"`
	DriverLicenseCategories     json.RawMessage `json:"driver_license_categories"`
	TherapistName               string          `json:"therapist_name"`
	ClinicName                  string          `json:"clinic_name"`
	DiseasesLast3Years          string          `json:"diseases_last3_years"`
	AdditionalInfo              string          `json:"additional_info"`

	ContactInfo       string                          `json:"contact_info"`
	TelegramUsername  string                          `json:"telegram_username"`
	InstagramUsername string                          `json:"instagram_username"`
	ClientType        string                          `json:"client_type"`
	IndividualProfile *models.ClientIndividualProfile `json:"individual_profile"`
	LegalProfile      *models.ClientLegalProfile      `json:"legal_profile"`
}

type updateClientRequest struct {
	Name       string `json:"name"`
	LastName   string `json:"last_name"`
	FirstName  string `json:"first_name"`
	MiddleName string `json:"middle_name"`
	BinIin     string `json:"bin_iin"`
	IIN        string `json:"iin"`

	IDNumber         string `json:"id_number"`
	PassportIdentity string `json:"passport_identity"` // единое поле
	PassportSeries   string `json:"passport_series"`   // deprecated
	PassportNumber   string `json:"passport_number"`   // deprecated

	Phone               string `json:"phone"`
	Email               string `json:"email"`
	Address             string `json:"address"`
	RegistrationAddress string `json:"registration_address"`
	ActualAddress       string `json:"actual_address"`

	Country                 string `json:"country"`
	TripPurpose             string `json:"trip_purpose"`
	BirthDate               string `json:"birth_date"`
	BirthPlace              string `json:"birth_place"`
	Citizenship             string `json:"citizenship"`
	Sex                     string `json:"sex"`
	MaritalStatus           string `json:"marital_status"`
	PassportIssueDate       string `json:"passport_issue_date"`
	PassportExpireDate      string `json:"passport_expire_date"`
	DriverLicenseIssueDate  string `json:"driver_license_issue_date"`
	DriverLicenseExpireDate string `json:"driver_license_expire_date"`
	IDIssueDate             string `json:"id_issue_date"`
	IDExpireDate            string `json:"id_expire_date"`

	PreviousLastName            *string          `json:"previous_last_name"`
	SpouseName                  *string          `json:"spouse_name"`
	SpouseContacts              *string          `json:"spouse_contacts"`
	HasChildren                 *bool            `json:"has_children"`
	ChildrenList                *json.RawMessage `json:"children_list"`
	Education                   *string          `json:"education"`
	EducationLevel              *string          `json:"education_level"`
	Job                         *string          `json:"job"`
	TripsLast5Years             *string          `json:"trips_last5_years"`
	RelativesInDestination      *string          `json:"relatives_in_destination"`
	TrustedPerson               *string          `json:"trusted_person"`
	Specialty                   *string          `json:"specialty"`
	TrustedPersonPhone          *string          `json:"trusted_person_phone"`
	DriverLicenseNumber         *string          `json:"driver_license_number"`
	EducationInstitutionName    *string          `json:"education_institution_name"`
	EducationInstitutionAddress *string          `json:"education_institution_address"`
	Position                    *string          `json:"position"`
	VisasReceived               *string          `json:"visas_received"`
	VisaRefusals                *string          `json:"visa_refusals"`
	Height                      *int16           `json:"height"`
	Weight                      *int16           `json:"weight"`
	DriverLicenseCategories     *json.RawMessage `json:"driver_license_categories"`
	TherapistName               *string          `json:"therapist_name"`
	ClinicName                  *string          `json:"clinic_name"`
	DiseasesLast3Years          *string          `json:"diseases_last3_years"`
	AdditionalInfo              *string          `json:"additional_info"`

	ContactInfo       string                          `json:"contact_info"`
	TelegramUsername  string                          `json:"telegram_username"`
	InstagramUsername string                          `json:"instagram_username"`
	ClientType        *string                         `json:"client_type"`
	IndividualProfile *models.ClientIndividualProfile `json:"individual_profile"`
	LegalProfile      *models.ClientLegalProfile      `json:"legal_profile"`
}

type patchClientRequest struct {
	Name       *string `json:"name"`
	LastName   *string `json:"last_name"`
	FirstName  *string `json:"first_name"`
	MiddleName *string `json:"middle_name"`
	BinIin     *string `json:"bin_iin"`
	IIN        *string `json:"iin"`

	IDNumber         *string `json:"id_number"`
	PassportIdentity *string `json:"passport_identity"` // единое поле
	PassportSeries   *string `json:"passport_series"`   // deprecated
	PassportNumber   *string `json:"passport_number"`   // deprecated

	Phone               *string `json:"phone"`
	Email               *string `json:"email"`
	Address             *string `json:"address"`
	RegistrationAddress *string `json:"registration_address"`
	ActualAddress       *string `json:"actual_address"`

	Country                     *string `json:"country"`
	EducationLevel              *string `json:"education_level"`
	TripPurpose                 *string `json:"trip_purpose"`
	BirthDate                   *string `json:"birth_date"`
	BirthPlace                  *string `json:"birth_place"`
	Citizenship                 *string `json:"citizenship"`
	Sex                         *string `json:"sex"`
	MaritalStatus               *string `json:"marital_status"`
	Specialty                   *string `json:"specialty"`
	TrustedPersonPhone          *string `json:"trusted_person_phone"`
	DriverLicenseNumber         *string `json:"driver_license_number"`
	EducationInstitutionName    *string `json:"education_institution_name"`
	EducationInstitutionAddress *string `json:"education_institution_address"`
	Position                    *string `json:"position"`
	VisasReceived               *string `json:"visas_received"`
	VisaRefusals                *string `json:"visa_refusals"`
	PassportIssueDate           *string `json:"passport_issue_date"`
	PassportExpireDate          *string `json:"passport_expire_date"`
	DriverLicenseIssueDate      *string `json:"driver_license_issue_date"`
	DriverLicenseExpireDate     *string `json:"driver_license_expire_date"`
	IDIssueDate                 *string `json:"id_issue_date"`
	IDExpireDate                *string `json:"id_expire_date"`
	ContactInfo                 *string `json:"contact_info"`
	TelegramUsername            *string `json:"telegram_username"`
	InstagramUsername           *string `json:"instagram_username"`
	ClientType                  *string `json:"client_type"`
}

func NewClientHandler(service *services.ClientService) *ClientHandler {
	return &ClientHandler{Service: service}
}

func parseDateField(field, value string, required bool) (*time.Time, error) {
	v, err := parseFlexibleDate(field, value, required)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, nil
	}
	t := *v
	return &t, nil
}

func collectMissingRedFields(req createClientRequest) []string {
	missing := make([]string, 0)
	trim := strings.TrimSpace
	if strings.ToLower(trim(req.ClientType)) == models.ClientTypeLegal {
		companyName := trim(req.Name)
		bin := trim(req.BinIin)
		contactName := ""
		contactPhone := trim(req.Phone)
		legalAddress := trim(req.Address)
		if req.LegalProfile != nil {
			if trim(req.LegalProfile.CompanyName) != "" {
				companyName = trim(req.LegalProfile.CompanyName)
			}
			if trim(req.LegalProfile.BIN) != "" {
				bin = trim(req.LegalProfile.BIN)
			}
			contactName = trim(req.LegalProfile.ContactPersonName)
			if trim(req.LegalProfile.ContactPersonPhone) != "" {
				contactPhone = trim(req.LegalProfile.ContactPersonPhone)
			}
			if trim(req.LegalProfile.LegalAddress) != "" {
				legalAddress = trim(req.LegalProfile.LegalAddress)
			}
		}
		if companyName == "" {
			missing = append(missing, "company_name")
		}
		if bin == "" {
			missing = append(missing, "bin")
		}
		if contactName == "" {
			missing = append(missing, "contact_person_name")
		}
		if contactPhone == "" {
			missing = append(missing, "contact_person_phone")
		}
		if legalAddress == "" {
			missing = append(missing, "legal_address")
		}
		return missing
	}
	if trim(req.Country) == "" {
		missing = append(missing, "country")
	}
	if trim(req.TripPurpose) == "" {
		missing = append(missing, "trip_purpose")
	}
	if trim(req.BirthDate) == "" {
		missing = append(missing, "birth_date")
	}
	if trim(req.Phone) == "" {
		missing = append(missing, "phone")
	}
	if trim(req.LastName) == "" {
		missing = append(missing, "last_name")
	}
	if trim(req.FirstName) == "" {
		missing = append(missing, "first_name")
	}
	return missing
}

func buildClientFromCreateRequest(req createClientRequest, userID int, birthDate, passportIssueDate, passportExpireDate, driverLicenseIssueDate, driverLicenseExpireDate *time.Time) *models.Client {
	passIdentity := req.PassportIdentity
	if passIdentity == "" && (req.PassportSeries != "" || req.PassportNumber != "") {
		passIdentity = strings.TrimSpace(req.PassportSeries + " " + req.PassportNumber)
	}
	client := &models.Client{OwnerID: userID, Name: req.Name, BinIin: req.BinIin, Address: req.Address, ContactInfo: req.ContactInfo, TelegramUsername: req.TelegramUsername, InstagramUsername: req.InstagramUsername, ClientType: req.ClientType, LastName: req.LastName, FirstName: req.FirstName, MiddleName: req.MiddleName, IIN: req.IIN, IDNumber: req.IDNumber, PassportIdentity: passIdentity, PassportSeries: req.PassportSeries, PassportNumber: req.PassportNumber, Phone: req.Phone, Email: req.Email, RegistrationAddress: req.RegistrationAddress, ActualAddress: req.ActualAddress, Country: req.Country, TripPurpose: req.TripPurpose, BirthDate: birthDate, BirthPlace: req.BirthPlace, Citizenship: req.Citizenship, Sex: req.Sex, MaritalStatus: req.MaritalStatus, PassportIssueDate: passportIssueDate, PassportExpireDate: passportExpireDate, DriverLicenseIssueDate: driverLicenseIssueDate, DriverLicenseExpireDate: driverLicenseExpireDate, PreviousLastName: req.PreviousLastName, SpouseName: req.SpouseName, SpouseContacts: req.SpouseContacts, HasChildren: req.HasChildren, ChildrenList: req.ChildrenList, Education: req.Education, EducationLevel: req.EducationLevel, Job: req.Job, TripsLast5Years: req.TripsLast5Years, RelativesInDestination: req.RelativesInDestination, TrustedPerson: req.TrustedPerson, Specialty: req.Specialty, TrustedPersonPhone: req.TrustedPersonPhone, DriverLicenseNumber: req.DriverLicenseNumber, EducationInstitutionName: req.EducationInstitutionName, EducationInstitutionAddress: req.EducationInstitutionAddress, Position: req.Position, VisasReceived: req.VisasReceived, VisaRefusals: req.VisaRefusals, Height: req.Height, Weight: req.Weight, DriverLicenseCategories: req.DriverLicenseCategories, TherapistName: req.TherapistName, ClinicName: req.ClinicName, DiseasesLast3Years: req.DiseasesLast3Years, AdditionalInfo: req.AdditionalInfo, CreatedAt: time.Now()}
	client.IndividualProfile = req.IndividualProfile
	client.LegalProfile = req.LegalProfile
	return client
}

// POST /clients
func (h *ClientHandler) Create(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if authz.IsReadOnly(roleID) {
		writeError(c, http.StatusForbidden, ReadOnlyRoleCode, "У вашей роли нет права создавать клиентов")
		return
	}

	var req createClientRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Некорректные данные клиента")
		return
	}

	missing := collectMissingRedFields(req)
	if len(missing) > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error_code": BadRequestCode, "message": "Не заполнены обязательные поля", "missing_fields": missing})
		return
	}

	requiredBirthDate := strings.ToLower(strings.TrimSpace(req.ClientType)) != models.ClientTypeLegal
	birthDate, err := parseDateField("birth_date", req.BirthDate, requiredBirthDate)
	if err != nil {
		writeDateError(c, err)
		return
	}
	passportIssueDate, err := parseDateField("passport_issue_date", req.PassportIssueDate, false)
	if err != nil {
		writeDateError(c, err)
		return
	}
	passportExpireDate, err := parseDateField("passport_expire_date", req.PassportExpireDate, false)
	if err != nil {
		writeDateError(c, err)
		return
	}
	driverLicenseIssueDate, err := parseDateField("driver_license_issue_date", req.DriverLicenseIssueDate, false)
	if err != nil {
		writeDateError(c, err)
		return
	}
	driverLicenseExpireDate, err := parseDateField("driver_license_expire_date", req.DriverLicenseExpireDate, false)
	if err != nil {
		writeDateError(c, err)
		return
	}

	idIssueDate, err := parseDateField("id_issue_date", req.IDIssueDate, false)
	if err != nil {
		writeDateError(c, err)
		return
	}
	idExpireDate, err := parseDateField("id_expire_date", req.IDExpireDate, false)
	if err != nil {
		writeDateError(c, err)
		return
	}

	client := buildClientFromCreateRequest(req, userID, birthDate, passportIssueDate, passportExpireDate, driverLicenseIssueDate, driverLicenseExpireDate)
	client.IDIssueDate, client.IDExpireDate = idIssueDate, idExpireDate
	id, err := h.Service.Create(client, userID, roleID)
	if err != nil {
		h.writeCreateClientError(c, err, userID, roleID)
		return
	}
	client.ID = int(id)
	c.JSON(http.StatusCreated, client)
}

func (h *ClientHandler) writeCreateClientError(c *gin.Context, err error, userID, roleID int) {
	if errors.Is(err, services.ErrClientAlreadyExists) {
		conflict(c, ClientAlreadyExists, "Клиент с таким БИН/ИИН уже существует")
		return
	}
	if errors.Is(err, services.ErrIndividualIINExists) {
		conflict(c, ConflictCode, "Клиент с таким ИИН уже существует")
		return
	}
	if errors.Is(err, services.ErrLegalBINExists) {
		conflict(c, ConflictCode, "Клиент с таким БИН уже существует")
		return
	}
	if errors.Is(err, services.ErrInvalidEmail) {
		badRequestWithCode(c, InvalidEmailCode, "Некорректный формат email")
		return
	}
	if errors.Is(err, services.ErrEmailAlreadyUsed) {
		conflict(c, EmailAlreadyUsedCode, "Этот email уже указан у другого клиента")
		return
	}
	if errors.Is(err, services.ErrReadOnly) {
		writeError(c, http.StatusForbidden, ReadOnlyRoleCode, "У вашей роли нет права создавать клиентов")
		return
	}
	if errors.Is(err, services.ErrUserBranchRequired) {
		writeError(c, http.StatusForbidden, UserBranchRequiredCode, "У вашего пользователя не указан филиал. Попросите администратора назначить филиал перед созданием клиента.")
		return
	}
	if errors.Is(err, services.ErrForbidden) {
		writeError(c, http.StatusForbidden, ForbiddenCode, "У вас нет права создавать клиентов")
		return
	}
	var missingErr *services.MissingFieldsError
	if errors.As(err, &missingErr) {
		c.JSON(http.StatusBadRequest, gin.H{"error_code": BadRequestCode, "message": "Не заполнены обязательные поля", "missing_fields": missingErr.Fields})
		return
	}
	if errors.Is(err, services.ErrClientTypeRequired) || errors.Is(err, services.ErrInvalidClientType) {
		badRequest(c, "Некорректный тип клиента: выберите физическое или юридическое лицо")
		return
	}
	if errors.Is(err, services.ErrInvalidEducationLevel) {
		badRequest(c, "Некорректное значение поля «Образование». Выберите вариант из списка")
		return
	}
	if errors.Is(err, services.ErrSchemaMismatch) {
		log.Printf("[clients][create][schema_mismatch] user_id=%d role_id=%d err=%v", userID, roleID, err)
		internalError(c, "Ошибка базы данных: не применена нужная миграция. Обратитесь к администратору")
		return
	}

	errText := strings.ToLower(err.Error())
	switch {
	case strings.Contains(errText, "name or"):
		badRequest(c, "Укажите имя и фамилию клиента или название компании")
	case strings.Contains(errText, "iin must be 12 digits"):
		badRequest(c, "ИИН должен состоять из 12 цифр")
	case strings.Contains(errText, "related record not found"):
		badRequest(c, "Не найдена связанная запись: пользователь, филиал или другая зависимость")
	case strings.Contains(errText, "invalid value for database constraint"):
		badRequest(c, "Некорректное значение одного из полей. Проверьте данные и попробуйте снова")
	default:
		log.Printf("[clients][create][error] user_id=%d role_id=%d err=%v", userID, roleID, err)
		badRequest(c, "Не удалось создать клиента. Проверьте заполненные поля и попробуйте снова")
	}
}

// PUT /clients/:id
func (h *ClientHandler) Update(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if authz.IsReadOnly(roleID) {
		forbidden(c, "У вашей роли нет права редактировать клиентов")
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		badRequest(c, "Некорректный ID клиента")
		return
	}
	current, err := h.Service.GetByID(id, userID, roleID)
	if err != nil || current == nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "У вас нет доступа к этому клиенту")
			return
		}
		notFound(c, ClientNotFoundCode, "Клиент не найден")
		return
	}
	var req updateClientRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Некорректные данные клиента")
		return
	}
	if err := applyClientUpdateRequest(current, req); err != nil {
		writeDateError(c, err)
		return
	}
	if err := h.Service.Update(current, userID, roleID); err != nil {
		if errors.Is(err, services.ErrClientAlreadyExists) {
			conflict(c, ClientAlreadyExists, "Клиент с таким БИН/ИИН уже существует")
			return
		}
		if errors.Is(err, services.ErrIndividualIINExists) {
			conflict(c, ConflictCode, "Клиент с таким ИИН уже существует")
			return
		}
		if errors.Is(err, services.ErrLegalBINExists) {
			conflict(c, ConflictCode, "Клиент с таким БИН уже существует")
			return
		}
		if errors.Is(err, services.ErrInvalidEmail) {
			badRequestWithCode(c, InvalidEmailCode, "Некорректный формат email")
			return
		}
		if errors.Is(err, services.ErrEmailAlreadyUsed) {
			conflict(c, EmailAlreadyUsedCode, "Этот email уже указан у другого клиента")
			return
		}
		if errors.Is(err, services.ErrClientNotFound) {
			notFound(c, ClientNotFoundCode, "Клиент не найден")
			return
		}
		if errors.Is(err, services.ErrClientEditNeedsApproval) {
			forbidden(c, "Редактирование клиента визовым отделом требует подтверждения администратора — отправьте запрос через Ленту")
			return
		}
		if errors.Is(err, services.ErrForbidden) || errors.Is(err, services.ErrReadOnly) {
			forbidden(c, "У вас нет права редактировать этого клиента")
			return
		}
		if errors.Is(err, services.ErrInvalidClientType) {
			badRequest(c, "Некорректный тип клиента: выберите физическое или юридическое лицо")
			return
		}
		if errors.Is(err, services.ErrInvalidEducationLevel) {
			badRequest(c, "Некорректное значение поля «Образование». Выберите вариант из списка")
			return
		}
		if errors.Is(err, services.ErrClientTypeImmutable) {
			conflict(c, ConflictCode, "Тип клиента нельзя менять после создания")
			return
		}
		if errors.Is(err, services.ErrSchemaMismatch) {
			log.Printf("[clients][update][schema_mismatch] client_id=%d user_id=%d role_id=%d err=%v", id, userID, roleID, err)
			internalError(c, "Ошибка базы данных: не применена нужная миграция. Обратитесь к администратору")
			return
		}
		log.Printf("[clients][update][error] client_id=%d user_id=%d role_id=%d err=%v", id, userID, roleID, err)
		badRequest(c, "Не удалось обновить клиента. Проверьте заполненные поля и попробуйте снова")
		return
	}
	c.JSON(http.StatusOK, current)
}


// applyClientUpdateRequest переносит данные формы редактирования на клиента.
// Им же применяется одобренная заявка на правку (ApplyClientEditPayload), чтобы
// правка через подтверждение сохраняла ровно те же поля, что и прямая.
func applyClientUpdateRequest(current *models.Client, req updateClientRequest) error {
	birthDate, err := parseDateField("birth_date", req.BirthDate, false)
	if err != nil {
		return err
	}
	passportIssueDate, err := parseDateField("passport_issue_date", req.PassportIssueDate, false)
	if err != nil {
		return err
	}
	passportExpireDate, err := parseDateField("passport_expire_date", req.PassportExpireDate, false)
	if err != nil {
		return err
	}
	driverLicenseIssueDate, err := parseDateField("driver_license_issue_date", req.DriverLicenseIssueDate, false)
	if err != nil {
		return err
	}
	driverLicenseExpireDate, err := parseDateField("driver_license_expire_date", req.DriverLicenseExpireDate, false)
	if err != nil {
		return err
	}
	idIssueDate, err := parseDateField("id_issue_date", req.IDIssueDate, false)
	if err != nil {
		return err
	}
	idExpireDate, err := parseDateField("id_expire_date", req.IDExpireDate, false)
	if err != nil {
		return err
	}
	current.Name, current.BinIin, current.Address, current.ContactInfo = req.Name, req.BinIin, req.Address, req.ContactInfo
	current.TelegramUsername, current.InstagramUsername = req.TelegramUsername, req.InstagramUsername
	if req.ClientType != nil {
		current.ClientType = *req.ClientType
	}
	current.LastName, current.FirstName, current.MiddleName = req.LastName, req.FirstName, req.MiddleName
	passIdentityUpd := req.PassportIdentity
	if passIdentityUpd == "" && (req.PassportSeries != "" || req.PassportNumber != "") {
		passIdentityUpd = strings.TrimSpace(req.PassportSeries + " " + req.PassportNumber)
	}
	current.IIN, current.IDNumber = req.IIN, req.IDNumber
	current.PassportIdentity, current.PassportSeries, current.PassportNumber = passIdentityUpd, req.PassportSeries, req.PassportNumber
	current.Phone, current.Email = req.Phone, req.Email
	current.RegistrationAddress, current.ActualAddress = req.RegistrationAddress, req.ActualAddress
	current.Country, current.TripPurpose, current.BirthDate = req.Country, req.TripPurpose, birthDate
	current.BirthPlace, current.Citizenship, current.Sex, current.MaritalStatus = req.BirthPlace, req.Citizenship, req.Sex, req.MaritalStatus
	current.PassportIssueDate, current.PassportExpireDate = passportIssueDate, passportExpireDate
	current.DriverLicenseIssueDate, current.DriverLicenseExpireDate = driverLicenseIssueDate, driverLicenseExpireDate
	current.IDIssueDate, current.IDExpireDate = idIssueDate, idExpireDate
	if req.PreviousLastName != nil {
		current.PreviousLastName = *req.PreviousLastName
	}
	if req.SpouseName != nil {
		current.SpouseName = *req.SpouseName
	}
	if req.SpouseContacts != nil {
		current.SpouseContacts = *req.SpouseContacts
	}
	if req.HasChildren != nil {
		v := *req.HasChildren
		current.HasChildren = &v
	}
	if req.ChildrenList != nil {
		if *req.ChildrenList == nil {
			current.ChildrenList = nil
		} else {
			current.ChildrenList = append(json.RawMessage(nil), (*req.ChildrenList)...)
		}
	}
	if req.Education != nil {
		current.Education = *req.Education
	}
	if req.EducationLevel != nil {
		current.EducationLevel = *req.EducationLevel
	}
	if req.Job != nil {
		current.Job = *req.Job
	}
	if req.TripsLast5Years != nil {
		current.TripsLast5Years = *req.TripsLast5Years
	}
	if req.RelativesInDestination != nil {
		current.RelativesInDestination = *req.RelativesInDestination
	}
	if req.TrustedPerson != nil {
		current.TrustedPerson = *req.TrustedPerson
	}
	if req.Specialty != nil {
		current.Specialty = *req.Specialty
	}
	if req.TrustedPersonPhone != nil {
		current.TrustedPersonPhone = *req.TrustedPersonPhone
	}
	if req.DriverLicenseNumber != nil {
		current.DriverLicenseNumber = *req.DriverLicenseNumber
	}
	if req.EducationInstitutionName != nil {
		current.EducationInstitutionName = *req.EducationInstitutionName
	}
	if req.EducationInstitutionAddress != nil {
		current.EducationInstitutionAddress = *req.EducationInstitutionAddress
	}
	if req.Position != nil {
		current.Position = *req.Position
	}
	if req.VisasReceived != nil {
		current.VisasReceived = *req.VisasReceived
	}
	if req.VisaRefusals != nil {
		current.VisaRefusals = *req.VisaRefusals
	}
	if req.Height != nil {
		v := *req.Height
		current.Height = &v
	}
	if req.Weight != nil {
		v := *req.Weight
		current.Weight = &v
	}
	if req.DriverLicenseCategories != nil {
		if *req.DriverLicenseCategories == nil {
			current.DriverLicenseCategories = nil
		} else {
			current.DriverLicenseCategories = append(json.RawMessage(nil), (*req.DriverLicenseCategories)...)
		}
	}
	if req.TherapistName != nil {
		current.TherapistName = *req.TherapistName
	}
	if req.ClinicName != nil {
		current.ClinicName = *req.ClinicName
	}
	if req.DiseasesLast3Years != nil {
		current.DiseasesLast3Years = *req.DiseasesLast3Years
	}
	if req.AdditionalInfo != nil {
		current.AdditionalInfo = *req.AdditionalInfo
	}
	// Профиль, загруженный из базы, — это СТАРЫЕ значения. Если оставить его,
	// normalizeAndValidate перепишет ими только что изменённые поля, и правка
	// молча потеряется (25.12.2026: так пропадали одобренные заявки).
	current.IndividualProfile = req.IndividualProfile
	if current.ClientType == models.ClientTypeLegal {
		lp := models.ClientLegalProfile{}
		if req.LegalProfile != nil {
			lp = *req.LegalProfile
		}
		fill := func(dst *string, v string) {
			if strings.TrimSpace(*dst) == "" {
				*dst = v
			}
		}
		fill(&lp.CompanyName, req.Name)
		fill(&lp.BIN, req.BinIin)
		fill(&lp.ContactPersonPhone, req.Phone)
		fill(&lp.ContactPersonEmail, req.Email)
		fill(&lp.LegalAddress, req.Address)
		// Остальные реквизиты дополнит ClientService.Update (mergeLegalProfile).
		current.LegalProfile = &lp
	} else {
		current.LegalProfile = nil
	}
	return nil
}

// DELETE /clients/:id
func (h *ClientHandler) Delete(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Некорректный ID клиента")
		return
	}

	userID, roleID := getUserAndRole(c)
	if !authz.CanHardDeleteBusinessEntity(roleID) {
		forbidden(c, "У вас нет права удалять клиентов")
		return
	}

	err = h.Service.Delete(id, userID, roleID)
	if err != nil {
		if errors.Is(err, services.ErrForbidden) || errors.Is(err, services.ErrReadOnly) {
			forbidden(c, "У вас нет права удалить этого клиента")
			return
		}
		if errors.Is(err, services.ErrClientNotFound) {
			notFound(c, ClientNotFoundCode, "Клиент не найден")
			return
		}
		if errors.Is(err, services.ErrClientInUse) {
			conflict(c, ClientInUseCode, "Клиента нельзя удалить: к нему привязаны сделки или документы")
			return
		}
		internalError(c, "Не удалось удалить клиента")
		return
	}

	c.Status(http.StatusNoContent)
}

type archiveClientRequest struct {
	Reason string `json:"reason"`
}

func (h *ClientHandler) Archive(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Некорректный ID клиента")
		return
	}
	var req archiveClientRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		badRequest(c, "Некорректные данные архивации")
		return
	}
	userID, roleID := getUserAndRole(c)
	if err := h.Service.ArchiveClient(id, userID, roleID, req.Reason); err != nil {
		if errors.Is(err, services.ErrForbidden) || errors.Is(err, services.ErrReadOnly) {
			forbidden(c, "У вас нет права архивировать этого клиента")
			return
		}
		if errors.Is(err, services.ErrClientNotFound) {
			notFound(c, ClientNotFoundCode, "Клиент не найден")
			return
		}
		internalError(c, "Не удалось архивировать клиента")
		return
	}
	client, _ := h.Service.GetByIDWithArchiveScope(id, userID, roleID, repositories.ArchiveScopeAll)
	c.JSON(http.StatusOK, client)
}

func (h *ClientHandler) Unarchive(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Некорректный ID клиента")
		return
	}
	userID, roleID := getUserAndRole(c)
	if err := h.Service.UnarchiveClient(id, userID, roleID); err != nil {
		if errors.Is(err, services.ErrForbidden) || errors.Is(err, services.ErrReadOnly) {
			forbidden(c, "У вас нет права разархивировать этого клиента")
			return
		}
		if errors.Is(err, services.ErrClientNotFound) {
			notFound(c, ClientNotFoundCode, "Клиент не найден")
			return
		}
		if errors.Is(err, services.ErrNotArchived) {
			badRequest(c, "Клиент не находится в архиве")
			return
		}
		internalError(c, "Не удалось разархивировать клиента")
		return
	}
	client, _ := h.Service.GetByID(id, userID, roleID)
	c.JSON(http.StatusOK, client)
}

// PATCH /clients/:id
func (h *ClientHandler) Patch(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	if authz.IsReadOnly(roleID) {
		forbidden(c, "У вашей роли нет права редактировать клиентов")
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		badRequest(c, "Некорректный ID клиента")
		return
	}
	var req patchClientRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "Некорректные данные клиента")
		return
	}
	updates := make(map[string]any)
	addS := func(k string, v *string) {
		if v != nil {
			updates[k] = *v
		}
	}
	addS("name", req.Name)
	addS("last_name", req.LastName)
	addS("first_name", req.FirstName)
	addS("middle_name", req.MiddleName)
	addS("bin_iin", req.BinIin)
	addS("iin", req.IIN)
	addS("id_number", req.IDNumber)
	addS("passport_identity", req.PassportIdentity)
	addS("passport_series", req.PassportSeries)
	addS("passport_number", req.PassportNumber)
	// Backward compat: if only legacy fields arrive, compute passport_identity.
	if req.PassportIdentity == nil && (req.PassportSeries != nil || req.PassportNumber != nil) {
		series := ""
		if req.PassportSeries != nil {
			series = *req.PassportSeries
		}
		number := ""
		if req.PassportNumber != nil {
			number = *req.PassportNumber
		}
		v := strings.TrimSpace(series + " " + number)
		updates["passport_identity"] = v
	}
	addS("phone", req.Phone)
	addS("email", req.Email)
	addS("address", req.Address)
	addS("registration_address", req.RegistrationAddress)
	addS("actual_address", req.ActualAddress)
	addS("country", req.Country)
	addS("education_level", req.EducationLevel)
	addS("trip_purpose", req.TripPurpose)
	addS("birth_place", req.BirthPlace)
	addS("citizenship", req.Citizenship)
	addS("sex", req.Sex)
	addS("marital_status", req.MaritalStatus)
	addS("specialty", req.Specialty)
	addS("trusted_person_phone", req.TrustedPersonPhone)
	addS("driver_license_number", req.DriverLicenseNumber)
	addS("education_institution_name", req.EducationInstitutionName)
	addS("education_institution_address", req.EducationInstitutionAddress)
	addS("position", req.Position)
	addS("visas_received", req.VisasReceived)
	addS("visa_refusals", req.VisaRefusals)
	addS("contact_info", req.ContactInfo)
	addS("telegram_username", req.TelegramUsername)
	addS("instagram_username", req.InstagramUsername)
	addS("client_type", req.ClientType)

	dateFields := map[string]*string{"birth_date": req.BirthDate, "passport_issue_date": req.PassportIssueDate, "passport_expire_date": req.PassportExpireDate, "driver_license_issue_date": req.DriverLicenseIssueDate, "driver_license_expire_date": req.DriverLicenseExpireDate, "id_issue_date": req.IDIssueDate, "id_expire_date": req.IDExpireDate}
	for field, ptr := range dateFields {
		if ptr == nil {
			continue
		}
		t, err := parseFlexibleDate(field, *ptr, false)
		if err != nil {
			writeDateError(c, err)
			return
		}
		updates[field] = t
	}
	updated, err := h.Service.Patch(id, updates, userID, roleID)
	if err != nil {
		if errors.Is(err, services.ErrClientNotFound) {
			notFound(c, ClientNotFoundCode, "Клиент не найден")
			return
		}
		if errors.Is(err, services.ErrInvalidEmail) {
			badRequestWithCode(c, InvalidEmailCode, "Некорректный формат email")
			return
		}
		if errors.Is(err, services.ErrEmailAlreadyUsed) {
			conflict(c, EmailAlreadyUsedCode, "Этот email уже указан у другого клиента")
			return
		}
		if errors.Is(err, services.ErrClientEditNeedsApproval) {
			forbidden(c, "Редактирование клиента визовым отделом требует подтверждения администратора — отправьте запрос через Ленту")
			return
		}
		if errors.Is(err, services.ErrForbidden) || errors.Is(err, services.ErrReadOnly) {
			forbidden(c, "У вас нет права редактировать этого клиента")
			return
		}
		if errors.Is(err, services.ErrInvalidClientType) {
			badRequest(c, "Некорректный тип клиента: выберите физическое или юридическое лицо")
			return
		}
		if errors.Is(err, services.ErrInvalidEducationLevel) {
			badRequest(c, "Некорректное значение поля «Образование». Выберите вариант из списка")
			return
		}
		if errors.Is(err, services.ErrClientTypeImmutable) {
			conflict(c, ConflictCode, "Тип клиента нельзя менять после создания")
			return
		}
		if errors.Is(err, services.ErrSchemaMismatch) {
			log.Printf("[clients][patch][schema_mismatch] client_id=%d user_id=%d role_id=%d err=%v", id, userID, roleID, err)
			internalError(c, "Ошибка базы данных: не применена нужная миграция. Обратитесь к администратору")
			return
		}
		log.Printf("[clients][patch][error] client_id=%d user_id=%d role_id=%d err=%v", id, userID, roleID, err)
		badRequest(c, "Не удалось обновить клиента. Проверьте заполненные поля и попробуйте снова")
		return
	}
	c.JSON(http.StatusOK, updated)
}

func writeDateError(c *gin.Context, err error) {
	var dErr *dateFieldError
	if errors.As(err, &dErr) {
		badRequestWithCode(c, InvalidDateFormatCode, "Некорректная дата в поле «"+clientDateFieldLabel(dErr.field)+"». Используйте формат ДД.ММ.ГГГГ")
		return
	}
	badRequest(c, "Некорректная дата. Используйте формат ДД.ММ.ГГГГ")
}

func clientDateFieldLabel(field string) string {
	switch field {
	case "birth_date":
		return "Дата рождения"
	case "passport_issue_date":
		return "Дата выдачи паспорта"
	case "passport_expire_date":
		return "Дата окончания паспорта"
	case "driver_license_issue_date":
		return "Дата выдачи водительского удостоверения"
	case "driver_license_expire_date":
		return "Дата окончания водительского удостоверения"
	case "id_issue_date":
		return "Дата выдачи удостоверения личности"
	case "id_expire_date":
		return "Дата окончания удостоверения личности"
	default:
		return field
	}
}

// GET /clients/:id
func (h *ClientHandler) GetByID(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		badRequest(c, "Некорректный ID клиента")
		return
	}
	userID, roleID := getUserAndRole(c)
	client, err := h.Service.GetByID(id, userID, roleID)
	if err != nil || client == nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "У вас нет доступа к этому клиенту")
			return
		}
		notFound(c, ClientNotFoundCode, "Клиент не найден")
		return
	}
	c.JSON(http.StatusOK, client)
}

func (h *ClientHandler) ListIndividuals(c *gin.Context) {
	h.listByPresetType(c, "individual")
}

func (h *ClientHandler) ListCompanies(c *gin.Context) {
	h.listByPresetType(c, "company")
}

func (h *ClientHandler) listByPresetType(c *gin.Context, kind string) {
	// Полный список клиентов доступен и МОП: заказчик просил, чтобы все
	// менеджеры видели всех клиентов (17.09.2026). Раньше здесь был жёсткий 403.
	userID, roleID := getUserAndRole(c)
	paginate := isPaginatedMode(c)
	page := 1
	size := 100
	offset := 0
	if paginate {
		page, size = normalizedPageAndSize(c)
		offset = offsetFromPage(page, size)
	} else {
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "100"))
		offset, _ = strconv.Atoi(c.DefaultQuery("offset", "0"))
		if limit < 1 {
			limit = 100
		}
		if offset < 0 {
			offset = 0
		}
		size = limit
	}
	scope, ok := archiveScopeFromQuery(c)
	if !ok {
		badRequest(c, "Некорректный фильтр архива")
		return
	}
	filter, err := clientListFilterFromQuery(c)
	if err != nil {
		badRequest(c, err.Error())
		return
	}

	var (
		clients []*models.Client
	)
	switch kind {
	case "individual":
		if paginate {
			pSvc, ok := h.Service.(clientPaginationService)
			if !ok {
				internalError(c, "Постраничная загрузка клиентов не поддерживается")
				return
			}
			var total int
			clients, total, err = pSvc.ListIndividualsForRoleWithTotal(userID, roleID, size, offset, filter, scope)
			if err == nil {
				c.JSON(http.StatusOK, models.PaginatedResponse[*models.Client]{Items: clients, Pagination: buildPaginationMeta(page, size, total)})
				return
			}
		} else {
			clients, err = h.Service.ListIndividualsForRole(userID, roleID, size, offset, filter, scope)
		}
	case "company":
		if paginate {
			pSvc, ok := h.Service.(clientPaginationService)
			if !ok {
				internalError(c, "Постраничная загрузка клиентов не поддерживается")
				return
			}
			var total int
			clients, total, err = pSvc.ListCompaniesForRoleWithTotal(userID, roleID, size, offset, filter, scope)
			if err == nil {
				c.JSON(http.StatusOK, models.PaginatedResponse[*models.Client]{Items: clients, Pagination: buildPaginationMeta(page, size, total)})
				return
			}
		} else {
			clients, err = h.Service.ListCompaniesForRole(userID, roleID, size, offset, filter, scope)
		}
	default:
		badRequest(c, "Некорректный тип списка клиентов")
		return
	}
	if err != nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "У вас нет доступа к списку клиентов")
			return
		}
		internalError(c, "Не удалось загрузить список клиентов")
		return
	}
	c.JSON(http.StatusOK, clients)
}

func (h *ClientHandler) List(c *gin.Context) {
	// См. listByPresetType: МОП тоже получает полный список клиентов.
	userID, roleID := getUserAndRole(c)
	paginate := isPaginatedMode(c)
	page := 1
	size := 100
	if paginate {
		page, size = normalizedPageAndSize(c)
	} else {
		page, _ = strconv.Atoi(c.DefaultQuery("page", "1"))
		size, _ = strconv.Atoi(c.DefaultQuery("size", "100"))
		if page < 1 {
			page = 1
		}
		if size < 1 {
			size = 100
		}
	}
	offset := offsetFromPage(page, size)
	filter, err := clientListFilterFromQuery(c)
	if err != nil {
		badRequest(c, err.Error())
		return
	}
	scope, ok := archiveScopeFromQuery(c)
	if !ok {
		badRequest(c, "Некорректный фильтр архива")
		return
	}
	if paginate {
		pSvc, ok := h.Service.(clientPaginationService)
		if !ok {
			internalError(c, "Постраничная загрузка клиентов не поддерживается")
			return
		}
		clients, total, err := pSvc.ListForRoleWithTotal(userID, roleID, size, offset, filter, scope)
		if err != nil {
			log.Printf("ClientHandler.List error: user_id=%d role_id=%d page=%d size=%d filter=%+v err=%v", userID, roleID, page, size, filter, err)
			if errors.Is(err, services.ErrForbidden) {
				forbidden(c, "У вас нет доступа к списку клиентов")
				return
			}
			if strings.Contains(err.Error(), "invalid client_type") {
				badRequest(c, "Некорректный тип клиента: выберите физическое или юридическое лицо")
				return
			}
			internalError(c, "Не удалось загрузить список клиентов")
			return
		}
		c.JSON(http.StatusOK, models.PaginatedResponse[*models.Client]{Items: clients, Pagination: buildPaginationMeta(page, size, total)})
		return
	}

	clients, err := h.Service.ListForRole(userID, roleID, size, offset, filter, scope)
	if err != nil {
		log.Printf("ClientHandler.List error: user_id=%d role_id=%d page=%d size=%d filter=%+v err=%v", userID, roleID, page, size, filter, err)
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "У вас нет доступа к списку клиентов")
			return
		}
		if strings.Contains(err.Error(), "invalid client_type") {
			badRequest(c, "Некорректный тип клиента: выберите физическое или юридическое лицо")
			return
		}
		internalError(c, "Не удалось загрузить список клиентов")
		return
	}
	c.JSON(http.StatusOK, clients)
}

func (h *ClientHandler) ListMy(c *gin.Context) {
	userID, roleID := getUserAndRole(c)
	paginate := isPaginatedMode(c)
	page := 1
	size := 100
	if paginate {
		page, size = normalizedPageAndSize(c)
	} else {
		page, _ = strconv.Atoi(c.DefaultQuery("page", "1"))
		size, _ = strconv.Atoi(c.DefaultQuery("size", "100"))
		if page < 1 {
			page = 1
		}
		if size < 1 {
			size = 100
		}
	}
	offset := offsetFromPage(page, size)
	filter, err := clientListFilterFromQuery(c)
	if err != nil {
		badRequest(c, err.Error())
		return
	}
	scope, ok := archiveScopeFromQuery(c)
	if !ok {
		badRequest(c, "Некорректный фильтр архива")
		return
	}
	if paginate {
		pSvc, ok := h.Service.(clientPaginationService)
		if !ok {
			internalError(c, "Постраничная загрузка клиентов не поддерживается")
			return
		}
		clients, total, err := pSvc.ListMineWithArchiveScopeAndTotal(userID, size, offset, filter, scope)
		if err != nil {
			log.Printf("ClientHandler.ListMy error: user_id=%d role_id=%d page=%d size=%d filter=%+v err=%v", userID, roleID, page, size, filter, err)
			if errors.Is(err, services.ErrForbidden) {
				forbidden(c, "У вас нет доступа к списку клиентов")
				return
			}
			if strings.Contains(err.Error(), "invalid client_type") {
				badRequest(c, "Некорректный тип клиента: выберите физическое или юридическое лицо")
				return
			}
			internalError(c, "Не удалось загрузить список клиентов")
			return
		}
		c.JSON(http.StatusOK, models.PaginatedResponse[*models.Client]{Items: clients, Pagination: buildPaginationMeta(page, size, total)})
		return
	}

	clients, err := h.Service.ListMineWithArchiveScope(userID, size, offset, filter, scope)
	if err != nil {
		log.Printf("ClientHandler.ListMy error: user_id=%d role_id=%d page=%d size=%d filter=%+v err=%v", userID, roleID, page, size, filter, err)
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "У вас нет доступа к списку клиентов")
			return
		}
		if strings.Contains(err.Error(), "invalid client_type") {
			badRequest(c, "Некорректный тип клиента: выберите физическое или юридическое лицо")
			return
		}
		internalError(c, "Не удалось загрузить список клиентов")
		return
	}
	c.JSON(http.StatusOK, clients)
}

// Restore возвращает клиента из корзины (ТЗ 04.07.2026, п.7.1; только админ).
func (h *ClientHandler) Restore(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Некорректный ID клиента")
		return
	}
	userID, roleID := getUserAndRole(c)
	svc, ok := h.Service.(*services.ClientService)
	if !ok {
		internalError(c, "Restore is not supported")
		return
	}
	if err := svc.RestoreClient(id, userID, roleID); err != nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		internalError(c, "Не удалось восстановить клиента")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// Purge окончательно удаляет клиента из корзины (только админ).
func (h *ClientHandler) Purge(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		badRequest(c, "Некорректный ID клиента")
		return
	}
	userID, roleID := getUserAndRole(c)
	svc, ok := h.Service.(*services.ClientService)
	if !ok {
		internalError(c, "Purge is not supported")
		return
	}
	if err := svc.PurgeClient(id, userID, roleID); err != nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "Forbidden")
			return
		}
		internalError(c, "Не удалось удалить клиента окончательно")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func clientListFilterFromQuery(c *gin.Context) (repositories.ClientListFilter, error) {
	filter := repositories.ClientListFilter{
		Query:      strings.TrimSpace(c.Query("q")),
		ClientType: strings.ToLower(strings.TrimSpace(c.Query("client_type"))),
		SortBy:     strings.ToLower(strings.TrimSpace(c.Query("sort_by"))),
		Order:      strings.ToLower(strings.TrimSpace(c.Query("order"))),
	}
	if filter.ClientType != "" && filter.ClientType != models.ClientTypeIndividual && filter.ClientType != models.ClientTypeLegal {
		return repositories.ClientListFilter{}, errors.New("Некорректный тип клиента: выберите физическое или юридическое лицо")
	}
	if raw := strings.TrimSpace(c.Query("has_deals")); raw != "" {
		hasDeals, err := strconv.ParseBool(raw)
		if err != nil {
			return repositories.ClientListFilter{}, errors.New("Некорректный фильтр наличия сделок")
		}
		filter.HasDeals = &hasDeals
	}
	filter.HideSitePending = c.Query("hide_site_pending") == "1" || c.Query("hide_site_pending") == "true"
	filter.DealStatusGroup = strings.ToLower(strings.TrimSpace(c.Query("deal_status_group")))
	if filter.DealStatusGroup != "" && filter.DealStatusGroup != "active" && filter.DealStatusGroup != "completed" && filter.DealStatusGroup != "closed" && filter.DealStatusGroup != "all" {
		return repositories.ClientListFilter{}, errors.New("Некорректный фильтр статуса сделок")
	}
	if filter.SortBy != "" && filter.SortBy != "created_at" && filter.SortBy != "name" && filter.SortBy != "display_name" && filter.SortBy != "client_type" {
		return repositories.ClientListFilter{}, errors.New("Некорректное поле сортировки")
	}
	if filter.Order != "" && filter.Order != "asc" && filter.Order != "desc" {
		return repositories.ClientListFilter{}, errors.New("Некорректный порядок сортировки")
	}
	if raw := strings.TrimSpace(c.Query("branch_id")); raw != "" {
		branchID, err := strconv.Atoi(raw)
		if err != nil || branchID <= 0 {
			return repositories.ClientListFilter{}, errors.New("Некорректный ID филиала")
		}
		filter.BranchID = &branchID
	}
	return filter, nil
}

func (h *ClientHandler) GetCompleteness(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		badRequest(c, "Некорректный ID клиента")
		return
	}
	userID, roleID := getUserAndRole(c)
	profile, err := h.Service.GetProfile(c.Request.Context(), id, userID, roleID)
	if err != nil {
		if errors.Is(err, services.ErrForbidden) {
			forbidden(c, "У вас нет доступа к этому клиенту")
			return
		}
		notFound(c, ClientNotFoundCode, "Клиент не найден")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"client_ref":     profile.ClientRef,
		"client_id":      profile.ClientRef.ClientID,
		"client_type":    profile.ClientRef.ClientType,
		"missing_yellow": profile.MissingYellow,
		"yellow_ready":   len(profile.MissingYellow) == 0,
	})
}
