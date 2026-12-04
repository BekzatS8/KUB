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
	return applyClientUpdateRequest(current, req)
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
