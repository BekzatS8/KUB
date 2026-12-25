package handlers

import (
	"encoding/json"
	"fmt"
	"time"

	"turcompany/internal/authz"
	"turcompany/internal/models"
	"turcompany/internal/services"
)

// ClientEditApplier применяет одобренную заявку на правку клиента (Лента,
// pending_edit_client) тем же кодом, что и прямое сохранение формы клиента.
// Раньше заявка шла через частичное обновление, которое знало только часть
// полей: даты, семья, работа, поездки, рост и вес после одобрения молча
// терялись (замечание 04.12.2026).
type ClientEditApplier struct{ Service *services.ClientService }

func NewClientEditApplier(s *services.ClientService) *ClientEditApplier {
	return &ClientEditApplier{Service: s}
}

// ApplyClientEdit — вызывается при одобрении заявки, с правами администратора.
func (a *ClientEditApplier) ApplyClientEdit(clientID int, payload []byte, reviewerID int) error {
	current, err := a.Service.GetByID(clientID, reviewerID, authz.RoleSystemAdmin)
	if err != nil {
		return err
	}
	if current == nil {
		return services.ErrClientNotFound
	}
	if err := ApplyClientEditPayload(current, payload); err != nil {
		return err
	}
	return a.Service.Update(current, reviewerID, authz.RoleSystemAdmin)
}

// ApplyClientEditPayload накладывает сохранённую форму на клиента. Поля,
// которых в заявке нет (заявки, отправленные старой версией формы), остаются
// как были, а не стираются.
func ApplyClientEditPayload(current *models.Client, payload []byte) error {
	req := updateRequestFromClient(current)
	if err := json.Unmarshal(payload, &req); err != nil {
		return fmt.Errorf("client edit payload: %w", err)
	}
	current.ClearLegal = nil
	if current.ClientType == models.ClientTypeLegal {
		var sent struct {
			Email        *string            `json:"email"`
			LegalProfile map[string]*string `json:"legal_profile"`
		}
		// В реквизитах только строки; нестроковое значение отсеял разбор выше.
		_ = json.Unmarshal(payload, &sent)
		for k, v := range sent.LegalProfile {
			if v != nil && *v == "" {
				current.ClearLegal = append(current.ClearLegal, k)
			}
		}
		if sent.Email != nil && *sent.Email == "" {
			current.ClearLegal = append(current.ClearLegal, "contact_person_email")
		}
	}
	return applyClientUpdateRequest(current, req)
}

// ClientEditForm — текущая карточка клиента в том же виде, в каком её присылает
// форма: с ней сравнивают заявку на правку. Доступ проверяется по роли
// вызывающего.
func (a *ClientEditApplier) ClientEditForm(clientID, userID, roleID int) (map[string]any, error) {
	current, err := a.Service.GetByID(clientID, userID, roleID)
	if err != nil {
		return nil, err
	}
	if current == nil {
		return nil, services.ErrClientNotFound
	}
	b, err := json.Marshal(fullUpdateRequestFromClient(current))
	if err != nil {
		return nil, err
	}
	form := map[string]any{}
	if err := json.Unmarshal(b, &form); err != nil {
		return nil, err
	}
	delete(form, "individual_profile")
	if current.ClientType == models.ClientTypeLegal {
		lp, _ := form["legal_profile"].(map[string]any)
		if lp == nil {
			lp = map[string]any{}
		}
		// У пустых реквизитов ключей в JSON нет (omitempty) — добавляем, чтобы
		// первое заполнение тоже считалось правкой.
		for _, k := range []string{"company_name", "bin", "contact_person_name", "contact_person_phone",
			"legal_address", "actual_address", "bank_name", "iban", "bik", "kbe", "additional_info"} {
			if _, ok := lp[k]; !ok {
				lp[k] = ""
			}
		}
		form["legal_profile"] = lp
	} else {
		delete(form, "legal_profile")
	}
	return form, nil
}

// fullUpdateRequestFromClient — форма со всеми полями, включая необязательные.
func fullUpdateRequestFromClient(c *models.Client) updateClientRequest {
	req := updateRequestFromClient(c)
	raw := func(v json.RawMessage) *json.RawMessage {
		if len(v) == 0 {
			v = json.RawMessage("null")
		}
		return &v
	}
	req.PreviousLastName, req.SpouseName, req.SpouseContacts = &c.PreviousLastName, &c.SpouseName, &c.SpouseContacts
	req.HasChildren, req.ChildrenList = c.HasChildren, raw(c.ChildrenList)
	req.Education, req.EducationLevel, req.Job = &c.Education, &c.EducationLevel, &c.Job
	req.TripsLast5Years, req.RelativesInDestination = &c.TripsLast5Years, &c.RelativesInDestination
	req.TrustedPerson, req.TrustedPersonPhone, req.Specialty = &c.TrustedPerson, &c.TrustedPersonPhone, &c.Specialty
	req.DriverLicenseNumber, req.DriverLicenseCategories = &c.DriverLicenseNumber, raw(c.DriverLicenseCategories)
	req.EducationInstitutionName, req.EducationInstitutionAddress = &c.EducationInstitutionName, &c.EducationInstitutionAddress
	req.Position, req.VisasReceived, req.VisaRefusals = &c.Position, &c.VisasReceived, &c.VisaRefusals
	req.Height, req.Weight = c.Height, c.Weight
	req.TherapistName, req.ClinicName, req.DiseasesLast3Years = &c.TherapistName, &c.ClinicName, &c.DiseasesLast3Years
	req.AdditionalInfo = &c.AdditionalInfo
	req.ClientType, req.LegalProfile = &c.ClientType, c.LegalProfile
	return req
}

// updateRequestFromClient заполняет обязательные (не-указательные) поля формы
// текущими значениями клиента. Указательные поля остаются nil — их
// applyClientUpdateRequest не трогает, пока их нет в заявке.
func updateRequestFromClient(c *models.Client) updateClientRequest {
	day := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.Format("2006-01-02")
	}
	return updateClientRequest{
		Name: c.Name, LastName: c.LastName, FirstName: c.FirstName, MiddleName: c.MiddleName,
		BinIin: c.BinIin, IIN: c.IIN,
		IDNumber: c.IDNumber, PassportIdentity: c.PassportIdentity,
		PassportSeries: c.PassportSeries, PassportNumber: c.PassportNumber,
		Phone: c.Phone, Email: c.Email, Address: c.Address,
		RegistrationAddress: c.RegistrationAddress, ActualAddress: c.ActualAddress,
		Country: c.Country, TripPurpose: c.TripPurpose, BirthDate: day(c.BirthDate),
		BirthPlace: c.BirthPlace, Citizenship: c.Citizenship, Sex: c.Sex, MaritalStatus: c.MaritalStatus,
		PassportIssueDate: day(c.PassportIssueDate), PassportExpireDate: day(c.PassportExpireDate),
		DriverLicenseIssueDate: day(c.DriverLicenseIssueDate), DriverLicenseExpireDate: day(c.DriverLicenseExpireDate),
		IDIssueDate: day(c.IDIssueDate), IDExpireDate: day(c.IDExpireDate),
		ContactInfo: c.ContactInfo, TelegramUsername: c.TelegramUsername, InstagramUsername: c.InstagramUsername,
	}
}
