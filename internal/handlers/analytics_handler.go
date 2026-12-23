package handlers

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"turcompany/internal/authz"
	"turcompany/internal/repositories"
)

// AnalyticsHandler — раздел «Аналитика» (04.12.2026). Доступ — по праву
// reports.view: администратор и ОКК видят всю компанию (фильтр по филиалу — по
// выбору), руководство — только свой филиал и его сотрудников (ТЗ «Доработки
// Ziperion» п.7).
type AnalyticsHandler struct {
	repo *repositories.AnalyticsRepository
}

// ownBranchOnly — филиал, которым ограничен сотрудник: 0 — без ограничения.
// ok=false — ответ уже отправлен.
func (h *AnalyticsHandler) ownBranchOnly(c *gin.Context) (int, bool) {
	userID, roleID := getUserAndRole(c)
	if roleID != authz.RoleManagement {
		return 0, true
	}
	branch, err := h.repo.UserBranchID(c.Request.Context(), userID)
	if err != nil {
		log.Printf("[analytics][err] user branch: %v", err)
		internalError(c, "Не удалось построить аналитику")
		return 0, false
	}
	if branch == 0 {
		forbidden(c, "Вашей учётной записи не назначен филиал — обратитесь к администратору")
		return 0, false
	}
	return branch, true
}

func NewAnalyticsHandler(repo *repositories.AnalyticsRepository) *AnalyticsHandler {
	return &AnalyticsHandler{repo: repo}
}

type analyticsResponse struct {
	From      string                         `json:"from"`
	To        string                         `json:"to"`
	PrevFrom  string                         `json:"prev_from"`
	PrevTo    string                         `json:"prev_to"`
	Group     string                         `json:"group"`
	KPI       *repositories.AnalyticsKPI     `json:"kpi"`
	PrevKPI   *repositories.AnalyticsKPI     `json:"prev_kpi"`
	Series    []repositories.AnalyticsPoint  `json:"series"`
	Sources   []repositories.AnalyticsSource `json:"sources"`
	Funnels   []repositories.AnalyticsFunnel `json:"funnels"`
	Employees []repositories.AnalyticsRow    `json:"employees"`
	Branches  []repositories.AnalyticsRow    `json:"branches"`
	Countries []repositories.AnalyticsCount  `json:"countries"`
	Heatmap   [7][24]int64                   `json:"heatmap"`
	// Звонки, задачи, клиенты и документы не делятся по воронкам и источникам.
	PartialFilters bool `json:"partial_filters"`
}

func optionalPositiveInt(c *gin.Context, key string) (*int, bool) {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return nil, true
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		badRequest(c, "Некорректный параметр "+key)
		return nil, false
	}
	return &v, true
}

// analyticsFilter — период и условия из запроса. Даты — ГГГГ-ММ-ДД по Астане,
// обе включительно; по умолчанию — текущий месяц.
func analyticsFilter(c *gin.Context) (repositories.AnalyticsFilter, bool) {
	loc := repositories.AnalyticsLoc
	now := time.Now().In(loc)
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	to := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	if v := c.Query("from"); v != "" {
		t, err := time.ParseInLocation(dateLayout, v, loc)
		if err != nil {
			badRequest(c, "Некорректная дата начала")
			return repositories.AnalyticsFilter{}, false
		}
		from = t
	}
	if v := c.Query("to"); v != "" {
		t, err := time.ParseInLocation(dateLayout, v, loc)
		if err != nil {
			badRequest(c, "Некорректная дата окончания")
			return repositories.AnalyticsFilter{}, false
		}
		to = t
	}
	if to.Before(from) {
		badRequest(c, "Дата окончания раньше даты начала")
		return repositories.AnalyticsFilter{}, false
	}
	if to.Sub(from) > 5*366*24*time.Hour {
		badRequest(c, "Слишком большой период — не больше 5 лет")
		return repositories.AnalyticsFilter{}, false
	}
	f := repositories.AnalyticsFilter{From: from, To: to.AddDate(0, 0, 1)}
	var ok bool
	if f.BranchID, ok = optionalPositiveInt(c, "branch_id"); !ok {
		return f, false
	}
	if f.UserID, ok = optionalPositiveInt(c, "user_id"); !ok {
		return f, false
	}
	if f.FunnelID, ok = optionalPositiveInt(c, "funnel_id"); !ok {
		return f, false
	}
	f.Source = strings.ToLower(strings.TrimSpace(c.Query("source")))
	return f, true
}

// GET /reports/analytics?from=&to=&branch_id=&user_id=&funnel_id=&source=&group=day|week|month
func (h *AnalyticsHandler) Get(c *gin.Context) {
	f, ok := analyticsFilter(c)
	if !ok {
		return
	}
	branch, ok := h.ownBranchOnly(c)
	if !ok {
		return
	}
	if branch != 0 {
		f.BranchID = &branch
		f.OnlyBranchStaff = true
	}
	days := int(f.To.Sub(f.From).Hours() / 24)
	group := c.Query("group")
	if group != "day" && group != "week" && group != "month" {
		switch {
		case days <= 45:
			group = "day"
		case days <= 200:
			group = "week"
		default:
			group = "month"
		}
	}
	// Прошлый период той же длины — для сравнения «было / стало».
	prev := f
	prev.To = f.From
	prev.From = f.From.AddDate(0, 0, -days)

	res := analyticsResponse{
		From: f.From.Format(dateLayout), To: f.To.AddDate(0, 0, -1).Format(dateLayout),
		PrevFrom: prev.From.Format(dateLayout), PrevTo: prev.To.AddDate(0, 0, -1).Format(dateLayout),
		Group: group, PartialFilters: f.FunnelID != nil || f.Source != "",
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	// Части отчёта считаются параллельно (не больше 4 запросов к базе сразу).
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
		slots    = make(chan struct{}, 4)
	)
	run := func(fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			if err := fn(); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
					cancel()
				}
				mu.Unlock()
			}
		}()
	}
	run(func() (err error) { res.KPI, err = h.repo.KPI(ctx, f); return })
	run(func() (err error) { res.PrevKPI, err = h.repo.KPI(ctx, prev); return })
	run(func() (err error) { res.Series, err = h.repo.Series(ctx, f, group); return })
	run(func() (err error) { res.Sources, err = h.repo.Sources(ctx, f); return })
	run(func() (err error) { res.Funnels, err = h.repo.Funnels(ctx, f); return })
	run(func() (err error) { res.Employees, err = h.repo.Employees(ctx, f); return })
	run(func() (err error) { res.Branches, err = h.repo.Branches(ctx, f); return })
	run(func() (err error) { res.Countries, err = h.repo.Countries(ctx, f); return })
	run(func() (err error) { res.Heatmap, err = h.repo.Heatmap(ctx, f); return })
	wg.Wait()
	if err := firstErr; err != nil {
		log.Printf("[analytics][err] %v", err)
		internalError(c, "Не удалось построить аналитику")
		return
	}
	c.JSON(http.StatusOK, res)
}

// GET /reports/analytics/options — филиалы, сотрудники, воронки, источники.
func (h *AnalyticsHandler) Options(c *gin.Context) {
	branch, ok := h.ownBranchOnly(c)
	if !ok {
		return
	}
	o, err := h.repo.Options(c.Request.Context(), branch)
	if err != nil {
		log.Printf("[analytics][err] options: %v", err)
		internalError(c, "Не удалось загрузить фильтры")
		return
	}
	c.JSON(http.StatusOK, o)
}
