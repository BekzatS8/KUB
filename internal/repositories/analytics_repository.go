package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Раздел «Аналитика» (04.12.2026): сводка по лидам, сделкам, звонкам,
// задачам, клиентам и документам за период, с разбивкой по дням, источникам,
// воронкам, сотрудникам и филиалам.
//
// Правила подсчёта:
//   - лиды и сделки — те, что созданы за период (когорта), и где они сейчас:
//     «в сделке», «отказ», «выиграна», «проиграна», «в работе»;
//   - удалённые и слитые в другой лид не считаются, архивные — считаются;
//   - филиал карточки — её собственный, а если не задан — филиал ответственного;
//   - даты — по Астане (UTC+5).

// AnalyticsLoc — часовой пояс отчётов.
var AnalyticsLoc = time.FixedZone("Asia/Almaty", 5*3600)

// AnalyticsFilter — условия отчёта. To — не включительно.
type AnalyticsFilter struct {
	From, To time.Time
	BranchID *int
	UserID   *int
	FunnelID *int
	Source   string
	// OnlyBranchStaff — в разбивке по сотрудникам только люди филиала BranchID
	// (руководство, ТЗ «Доработки Ziperion» п.7).
	OnlyBranchStaff bool
}

type AnalyticsRepository struct{ db *sql.DB }

func NewAnalyticsRepository(db *sql.DB) *AnalyticsRepository { return &AnalyticsRepository{db: db} }

// q — построитель условий с нумерованными параметрами.
type q struct{ args []any }

func (b *q) p(v any) string { b.args = append(b.args, v); return fmt.Sprintf("$%d", len(b.args)) }

// entityCols — какие поля у сущности отвечают за дату, ответственного, филиал.
type entityCols struct {
	date, owner, branch, funnel, source string
}

func (b *q) where(f AnalyticsFilter, c entityCols, base ...string) string {
	w := append([]string{}, base...)
	w = append(w, c.date+" >= "+b.p(f.From), c.date+" < "+b.p(f.To))
	if f.BranchID != nil && c.branch != "" {
		w = append(w, c.branch+" = "+b.p(*f.BranchID))
	}
	if f.UserID != nil && c.owner != "" {
		w = append(w, c.owner+" = "+b.p(*f.UserID))
	}
	if f.FunnelID != nil && c.funnel != "" {
		w = append(w, c.funnel+" = "+b.p(*f.FunnelID))
	}
	if f.Source != "" && c.source != "" {
		w = append(w, sourceExpr(c.source)+" = "+b.p(f.Source))
	}
	return strings.Join(w, " AND ")
}

func sourceExpr(col string) string {
	// Заявки сайта пишутся как website, site и web — для отчёта это один источник.
	src := "LOWER(BTRIM(" + col + "))"
	return "CASE WHEN " + src + " IN ('site', 'web') THEN 'website' ELSE COALESCE(NULLIF(" + src + ", ''), 'unknown') END"
}

var (
	leadCols   = entityCols{date: "l.created_at", owner: "l.owner_id", branch: "COALESCE(l.branch_id, lo.branch_id)", funnel: "l.funnel_id", source: "l.source"}
	dealCols   = entityCols{date: "d.created_at", owner: "d.owner_id", branch: "COALESCE(d.branch_id, dou.branch_id)", funnel: "d.funnel_id", source: "dl.source"}
	callCols   = entityCols{date: "COALESCE(c.started_at, c.created_at)", owner: "c.manager_id", branch: "COALESCE(c.branch_id, cu.branch_id)"}
	taskCols   = entityCols{date: "t.created_at", owner: "t.assignee_id", branch: "COALESCE(t.branch_id, tu.branch_id)"}
	clientCols = entityCols{date: "cl.created_at", owner: "cl.owner_id", branch: "COALESCE(cl.branch_id, clu.branch_id)"}
	docCols    = entityCols{date: "doc.signed_at", owner: "doc.created_by", branch: "doc.branch_id"}
)

const (
	leadFrom = ` FROM leads l LEFT JOIN users lo ON lo.id = l.owner_id LEFT JOIN funnel_stages ls ON ls.id = l.stage_id `
	leadBase = `l.deleted_at IS NULL AND l.merged_into_id IS NULL`
	dealFrom = ` FROM deals d LEFT JOIN users dou ON dou.id = d.owner_id LEFT JOIN leads dl ON dl.id = d.lead_id LEFT JOIN funnel_stages ds ON ds.id = d.stage_id `
	dealBase = `d.deleted_at IS NULL`
	callFrom = ` FROM telephony_calls c LEFT JOIN users cu ON cu.id = c.manager_id `
	taskFrom = ` FROM tasks t LEFT JOIN users tu ON tu.id = t.assignee_id `
	taskBase = `t.deleted_at IS NULL`

	leadConverted = `(l.status = 'converted')`
	leadLost      = `(l.status = 'cancelled' OR ls.type = 'lost' OR COALESCE(ls.is_rejection, FALSE))`
	dealWon       = `(d.status = 'won' OR ds.type = 'won')`
	dealLost      = `(d.status IN ('lost', 'cancelled') OR ds.type = 'lost')`
	dealAmount    = `CASE WHEN COALESCE(NULLIF(d.currency, ''), 'KZT') = 'KZT' THEN COALESCE(d.amount, 0) ELSE 0 END`
	dealPrepay    = `CASE WHEN COALESCE(NULLIF(d.currency, ''), 'KZT') = 'KZT' THEN COALESCE(d.prepayment, 0) ELSE 0 END`
	callAnswered  = `(c.answered_at IS NOT NULL OR (c.status IN ('answered', 'completed') AND COALESCE(c.duration_seconds, 0) > 0))`
	callInbound   = `(c.direction = 'inbound' OR c.status = 'incoming' OR (c.direction IS NULL AND c.status = 'missed'))`
	taskOpen      = `(t.status NOT IN ('done', 'cancelled'))`
)

// ---- KPI ----

type AnalyticsKPI struct {
	Leads          int64   `json:"leads"`
	LeadsConverted int64   `json:"leads_converted"`
	LeadsLost      int64   `json:"leads_lost"`
	LeadsHanded    int64   `json:"leads_handed"` // переданы из колл-центра в продажи
	Deals          int64   `json:"deals"`
	DealsWon       int64   `json:"deals_won"`
	DealsLost      int64   `json:"deals_lost"`
	DealsAmount    float64 `json:"deals_amount"`
	WonAmount      float64 `json:"won_amount"`
	Prepayment     float64 `json:"prepayment"`
	Calls          int64   `json:"calls"`
	CallsInbound   int64   `json:"calls_inbound"`
	CallsOutbound  int64   `json:"calls_outbound"`
	CallsAnswered  int64   `json:"calls_answered"`
	CallsMissed    int64   `json:"calls_missed"`
	CallSeconds    int64   `json:"call_seconds"`
	TasksCreated   int64   `json:"tasks_created"`
	TasksDone      int64   `json:"tasks_done"`
	TasksOverdue   int64   `json:"tasks_overdue"` // из созданных за период: не выполнены и срок прошёл
	ClientsNew     int64   `json:"clients_new"`
	DocsSigned     int64   `json:"docs_signed"`
}

// KPI — показатели за период.
func (r *AnalyticsRepository) KPI(ctx context.Context, f AnalyticsFilter) (*AnalyticsKPI, error) {
	k := &AnalyticsKPI{}
	b := &q{}
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*),
		COUNT(*) FILTER (WHERE `+leadConverted+`),
		COUNT(*) FILTER (WHERE NOT `+leadConverted+` AND `+leadLost+`),
		COUNT(*) FILTER (WHERE l.handed_to_sales_at IS NOT NULL)`+leadFrom+`WHERE `+b.where(f, leadCols, leadBase), b.args...).
		Scan(&k.Leads, &k.LeadsConverted, &k.LeadsLost, &k.LeadsHanded); err != nil {
		return nil, fmt.Errorf("kpi leads: %w", err)
	}
	b = &q{}
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*),
		COUNT(*) FILTER (WHERE `+dealWon+`), COUNT(*) FILTER (WHERE NOT `+dealWon+` AND `+dealLost+`),
		COALESCE(SUM(`+dealAmount+`), 0), COALESCE(SUM(`+dealAmount+`) FILTER (WHERE `+dealWon+`), 0), COALESCE(SUM(`+dealPrepay+`), 0)`+
		dealFrom+`WHERE `+b.where(f, dealCols, dealBase), b.args...).
		Scan(&k.Deals, &k.DealsWon, &k.DealsLost, &k.DealsAmount, &k.WonAmount, &k.Prepayment); err != nil {
		return nil, fmt.Errorf("kpi deals: %w", err)
	}
	// Звонки, задачи, клиенты и документы не привязаны к воронке и источнику.
	if f.FunnelID == nil && f.Source == "" {
		b = &q{}
		if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*),
			COUNT(*) FILTER (WHERE `+callInbound+`), COUNT(*) FILTER (WHERE NOT `+callInbound+`),
			COUNT(*) FILTER (WHERE `+callAnswered+`), COUNT(*) FILTER (WHERE `+callInbound+` AND NOT `+callAnswered+`),
			COALESCE(SUM(COALESCE(c.duration_seconds, 0)) FILTER (WHERE `+callAnswered+`), 0)`+callFrom+`WHERE `+b.where(f, callCols), b.args...).
			Scan(&k.Calls, &k.CallsInbound, &k.CallsOutbound, &k.CallsAnswered, &k.CallsMissed, &k.CallSeconds); err != nil {
			return nil, fmt.Errorf("kpi calls: %w", err)
		}
		b = &q{}
		if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE t.status = 'done'),
			COUNT(*) FILTER (WHERE `+taskOpen+` AND t.due_date IS NOT NULL AND t.due_date < NOW())`+taskFrom+`WHERE `+b.where(f, taskCols, taskBase), b.args...).
			Scan(&k.TasksCreated, &k.TasksDone, &k.TasksOverdue); err != nil {
			return nil, fmt.Errorf("kpi tasks: %w", err)
		}
		b = &q{}
		if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM clients cl LEFT JOIN users clu ON clu.id = cl.owner_id WHERE `+
			b.where(f, clientCols, "cl.deleted_at IS NULL"), b.args...).Scan(&k.ClientsNew); err != nil {
			return nil, fmt.Errorf("kpi clients: %w", err)
		}
		b = &q{}
		if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents doc WHERE `+
			b.where(f, docCols, "doc.deleted_at IS NULL", "doc.status = 'signed'"), b.args...).Scan(&k.DocsSigned); err != nil {
			return nil, fmt.Errorf("kpi docs: %w", err)
		}
	}
	return k, nil
}

// ---- динамика ----

type AnalyticsPoint struct {
	Date      string  `json:"date"` // начало периода, ГГГГ-ММ-ДД
	Leads     int64   `json:"leads"`
	Deals     int64   `json:"deals"`
	Won       int64   `json:"won"`
	WonAmount float64 `json:"won_amount"`
	Calls     int64   `json:"calls"`
}

// Series — динамика по дням, неделям или месяцам (group: day|week|month).
func (r *AnalyticsRepository) Series(ctx context.Context, f AnalyticsFilter, group string) ([]AnalyticsPoint, error) {
	if group != "week" && group != "month" {
		group = "day"
	}
	bucket := func(col string) string {
		return fmt.Sprintf("to_char(date_trunc('%s', (%s) AT TIME ZONE 'Asia/Almaty'), 'YYYY-MM-DD')", group, col)
	}
	points := map[string]*AnalyticsPoint{}
	get := func(d string) *AnalyticsPoint {
		if p, ok := points[d]; ok {
			return p
		}
		p := &AnalyticsPoint{Date: d}
		points[d] = p
		return p
	}
	b := &q{}
	rows, err := r.db.QueryContext(ctx, `SELECT `+bucket("l.created_at")+`, COUNT(*)`+leadFrom+`WHERE `+b.where(f, leadCols, leadBase)+` GROUP BY 1`, b.args...)
	if err != nil {
		return nil, fmt.Errorf("series leads: %w", err)
	}
	for rows.Next() {
		var d string
		var n int64
		if err := rows.Scan(&d, &n); err != nil {
			rows.Close()
			return nil, err
		}
		get(d).Leads = n
	}
	rows.Close()

	b = &q{}
	rows, err = r.db.QueryContext(ctx, `SELECT `+bucket("d.created_at")+`, COUNT(*), COUNT(*) FILTER (WHERE `+dealWon+`),
		COALESCE(SUM(`+dealAmount+`) FILTER (WHERE `+dealWon+`), 0)`+dealFrom+`WHERE `+b.where(f, dealCols, dealBase)+` GROUP BY 1`, b.args...)
	if err != nil {
		return nil, fmt.Errorf("series deals: %w", err)
	}
	for rows.Next() {
		var d string
		var n, w int64
		var amt float64
		if err := rows.Scan(&d, &n, &w, &amt); err != nil {
			rows.Close()
			return nil, err
		}
		p := get(d)
		p.Deals, p.Won, p.WonAmount = n, w, amt
	}
	rows.Close()

	if f.FunnelID == nil && f.Source == "" {
		b = &q{}
		rows, err = r.db.QueryContext(ctx, `SELECT `+bucket(callCols.date)+`, COUNT(*)`+callFrom+`WHERE `+b.where(f, callCols)+` GROUP BY 1`, b.args...)
		if err != nil {
			return nil, fmt.Errorf("series calls: %w", err)
		}
		for rows.Next() {
			var d string
			var n int64
			if err := rows.Scan(&d, &n); err != nil {
				rows.Close()
				return nil, err
			}
			get(d).Calls = n
		}
		rows.Close()
	}

	// Все периоды подряд, включая пустые.
	out := []AnalyticsPoint{}
	from := f.From.In(AnalyticsLoc)
	cur := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, AnalyticsLoc)
	switch group {
	case "week":
		cur = cur.AddDate(0, 0, -((int(cur.Weekday()) + 6) % 7))
	case "month":
		cur = time.Date(cur.Year(), cur.Month(), 1, 0, 0, 0, 0, AnalyticsLoc)
	}
	for i := 0; cur.Before(f.To) && i < 2000; i++ {
		d := cur.Format("2006-01-02")
		if p, ok := points[d]; ok {
			out = append(out, *p)
		} else {
			out = append(out, AnalyticsPoint{Date: d})
		}
		switch group {
		case "week":
			cur = cur.AddDate(0, 0, 7)
		case "month":
			cur = cur.AddDate(0, 1, 0)
		default:
			cur = cur.AddDate(0, 0, 1)
		}
	}
	return out, nil
}

// ---- источники ----

type AnalyticsSource struct {
	Source    string  `json:"source"`
	Leads     int64   `json:"leads"`
	Converted int64   `json:"converted"`
	Won       int64   `json:"won"`
	WonAmount float64 `json:"won_amount"`
}

// Sources — откуда пришли лиды и сколько из них дошло до сделки и оплаты.
func (r *AnalyticsRepository) Sources(ctx context.Context, f AnalyticsFilter) ([]AnalyticsSource, error) {
	b := &q{}
	rows, err := r.db.QueryContext(ctx, `
		SELECT `+sourceExpr("l.source")+` AS src, COUNT(*), COUNT(*) FILTER (WHERE `+leadConverted+`),
		       COUNT(DISTINCT d.id) FILTER (WHERE `+dealWon+`),
		       COALESCE(SUM(`+dealAmount+`) FILTER (WHERE `+dealWon+`), 0)`+leadFrom+`
		LEFT JOIN deals d ON d.lead_id = l.id AND d.deleted_at IS NULL
		LEFT JOIN funnel_stages ds ON ds.id = d.stage_id
		WHERE `+b.where(f, leadCols, leadBase)+` GROUP BY 1 ORDER BY 2 DESC`, b.args...)
	if err != nil {
		return nil, fmt.Errorf("sources: %w", err)
	}
	defer rows.Close()
	out := []AnalyticsSource{}
	for rows.Next() {
		var s AnalyticsSource
		if err := rows.Scan(&s.Source, &s.Leads, &s.Converted, &s.Won, &s.WonAmount); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ---- воронки ----

type AnalyticsStage struct {
	StageID  int    `json:"stage_id"`
	Name     string `json:"name"`
	Color    string `json:"color"`
	Type     string `json:"type"`
	Position int    `json:"position"`
	Leads    int64  `json:"leads"`
	Deals    int64  `json:"deals"`
}

type AnalyticsFunnel struct {
	FunnelID int              `json:"funnel_id"`
	Name     string           `json:"name"`
	Stages   []AnalyticsStage `json:"stages"`
}

// Funnels — где сейчас находятся лиды и сделки, появившиеся за период.
func (r *AnalyticsRepository) Funnels(ctx context.Context, f AnalyticsFilter) ([]AnalyticsFunnel, error) {
	b := &q{}
	leadWhere := b.where(f, leadCols, leadBase, "NOT "+leadConverted, "l.stage_id IS NOT NULL")
	dealWhere := b.where(f, dealCols, dealBase, "d.stage_id IS NOT NULL")
	funnelCond := "fn.is_active"
	if f.FunnelID != nil {
		funnelCond = "fn.id = " + b.p(*f.FunnelID)
	}
	rows, err := r.db.QueryContext(ctx, `
		WITH lc AS (SELECT l.stage_id, COUNT(*) n`+leadFrom+`WHERE `+leadWhere+` GROUP BY 1),
		     dc AS (SELECT d.stage_id, COUNT(*) n`+dealFrom+`WHERE `+dealWhere+` GROUP BY 1)
		SELECT fn.id, fn.name, s.id, s.name, COALESCE(s.color, ''), COALESCE(s.type, 'regular'), s.position,
		       COALESCE(lc.n, 0), COALESCE(dc.n, 0)
		FROM funnels fn
		JOIN funnel_stages s ON s.funnel_id = fn.id
		LEFT JOIN lc ON lc.stage_id = s.id
		LEFT JOIN dc ON dc.stage_id = s.id
		WHERE `+funnelCond+` AND (s.is_active OR COALESCE(lc.n, 0) + COALESCE(dc.n, 0) > 0)
		ORDER BY fn.sort_order, fn.id, s.position, s.id`, b.args...)
	if err != nil {
		return nil, fmt.Errorf("funnels: %w", err)
	}
	defer rows.Close()
	out := []AnalyticsFunnel{}
	for rows.Next() {
		var fid int
		var fname string
		var s AnalyticsStage
		if err := rows.Scan(&fid, &fname, &s.StageID, &s.Name, &s.Color, &s.Type, &s.Position, &s.Leads, &s.Deals); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].FunnelID != fid {
			out = append(out, AnalyticsFunnel{FunnelID: fid, Name: fname, Stages: []AnalyticsStage{}})
		}
		out[len(out)-1].Stages = append(out[len(out)-1].Stages, s)
	}
	return out, rows.Err()
}

// ---- сотрудники и филиалы ----

type AnalyticsRow struct {
	ID             int     `json:"id"`
	Name           string  `json:"name"`
	Role           string  `json:"role,omitempty"`
	Branch         string  `json:"branch,omitempty"`
	Leads          int64   `json:"leads"`
	LeadsConverted int64   `json:"leads_converted"`
	LeadsHanded    int64   `json:"leads_handed"`
	Deals          int64   `json:"deals"`
	DealsWon       int64   `json:"deals_won"`
	DealsAmount    float64 `json:"deals_amount"`
	WonAmount      float64 `json:"won_amount"`
	Calls          int64   `json:"calls"`
	CallsAnswered  int64   `json:"calls_answered"`
	CallsMissed    int64   `json:"calls_missed"`
	CallSeconds    int64   `json:"call_seconds"`
	TasksDone      int64   `json:"tasks_done"`
	TasksOverdue   int64   `json:"tasks_overdue"`
	ClientsNew     int64   `json:"clients_new"`
}

// breakdown считает показатели по ключу: ответственному (byUser) или филиалу.
func (r *AnalyticsRepository) breakdown(ctx context.Context, f AnalyticsFilter, byUser bool) (map[int]*AnalyticsRow, error) {
	rowsBy := map[int]*AnalyticsRow{}
	get := func(id int) *AnalyticsRow {
		if x, ok := rowsBy[id]; ok {
			return x
		}
		x := &AnalyticsRow{ID: id}
		rowsBy[id] = x
		return x
	}
	key := func(c entityCols) string {
		if byUser {
			return "COALESCE(" + c.owner + ", 0)"
		}
		return "COALESCE(" + c.branch + ", 0)"
	}
	type scanFn func(rs *sql.Rows) error
	run := func(sqlText string, args []any, fn scanFn) error {
		rs, err := r.db.QueryContext(ctx, sqlText, args...)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			if err := fn(rs); err != nil {
				return err
			}
		}
		return rs.Err()
	}

	b := &q{}
	if err := run(`SELECT `+key(leadCols)+`, COUNT(*), COUNT(*) FILTER (WHERE `+leadConverted+`)`+leadFrom+`WHERE `+b.where(f, leadCols, leadBase)+` GROUP BY 1`, b.args,
		func(rs *sql.Rows) error {
			var id int
			var n, conv int64
			if err := rs.Scan(&id, &n, &conv); err != nil {
				return err
			}
			x := get(id)
			x.Leads, x.LeadsConverted = n, conv
			return nil
		}); err != nil {
		return nil, fmt.Errorf("breakdown leads: %w", err)
	}
	// Передал в продажи — тот, кто передал (оператор колл-центра).
	handedCols := entityCols{date: "l.handed_to_sales_at", owner: "l.handed_to_sales_by", branch: "COALESCE(l.branch_id, hb.branch_id)", funnel: "", source: "l.source"}
	b = &q{}
	if err := run(`SELECT `+key(handedCols)+`, COUNT(*) FROM leads l LEFT JOIN users hb ON hb.id = l.handed_to_sales_by WHERE `+
		b.where(f, handedCols, leadBase)+` GROUP BY 1`, b.args,
		func(rs *sql.Rows) error {
			var id int
			var n int64
			if err := rs.Scan(&id, &n); err != nil {
				return err
			}
			get(id).LeadsHanded = n
			return nil
		}); err != nil {
		return nil, fmt.Errorf("breakdown handed: %w", err)
	}
	b = &q{}
	if err := run(`SELECT `+key(dealCols)+`, COUNT(*), COUNT(*) FILTER (WHERE `+dealWon+`), COALESCE(SUM(`+dealAmount+`), 0),
		COALESCE(SUM(`+dealAmount+`) FILTER (WHERE `+dealWon+`), 0)`+dealFrom+`WHERE `+b.where(f, dealCols, dealBase)+` GROUP BY 1`, b.args,
		func(rs *sql.Rows) error {
			var id int
			var n, w int64
			var amt, wamt float64
			if err := rs.Scan(&id, &n, &w, &amt, &wamt); err != nil {
				return err
			}
			x := get(id)
			x.Deals, x.DealsWon, x.DealsAmount, x.WonAmount = n, w, amt, wamt
			return nil
		}); err != nil {
		return nil, fmt.Errorf("breakdown deals: %w", err)
	}
	if f.FunnelID == nil && f.Source == "" {
		b = &q{}
		if err := run(`SELECT `+key(callCols)+`, COUNT(*), COUNT(*) FILTER (WHERE `+callAnswered+`),
			COUNT(*) FILTER (WHERE `+callInbound+` AND NOT `+callAnswered+`),
			COALESCE(SUM(COALESCE(c.duration_seconds, 0)) FILTER (WHERE `+callAnswered+`), 0)`+callFrom+`WHERE `+b.where(f, callCols)+` GROUP BY 1`, b.args,
			func(rs *sql.Rows) error {
				var id int
				var n, a, m, sec int64
				if err := rs.Scan(&id, &n, &a, &m, &sec); err != nil {
					return err
				}
				x := get(id)
				x.Calls, x.CallsAnswered, x.CallsMissed, x.CallSeconds = n, a, m, sec
				return nil
			}); err != nil {
			return nil, fmt.Errorf("breakdown calls: %w", err)
		}
		b = &q{}
		if err := run(`SELECT `+key(taskCols)+`, COUNT(*) FILTER (WHERE t.status = 'done'),
			COUNT(*) FILTER (WHERE `+taskOpen+` AND t.due_date IS NOT NULL AND t.due_date < NOW())`+taskFrom+`WHERE `+b.where(f, taskCols, taskBase)+` GROUP BY 1`, b.args,
			func(rs *sql.Rows) error {
				var id int
				var d, o int64
				if err := rs.Scan(&id, &d, &o); err != nil {
					return err
				}
				x := get(id)
				x.TasksDone, x.TasksOverdue = d, o
				return nil
			}); err != nil {
			return nil, fmt.Errorf("breakdown tasks: %w", err)
		}
		b = &q{}
		if err := run(`SELECT `+key(clientCols)+`, COUNT(*) FROM clients cl LEFT JOIN users clu ON clu.id = cl.owner_id WHERE `+
			b.where(f, clientCols, "cl.deleted_at IS NULL")+` GROUP BY 1`, b.args,
			func(rs *sql.Rows) error {
				var id int
				var n int64
				if err := rs.Scan(&id, &n); err != nil {
					return err
				}
				get(id).ClientsNew = n
				return nil
			}); err != nil {
			return nil, fmt.Errorf("breakdown clients: %w", err)
		}
	}
	return rowsBy, nil
}

func userDisplayName(alias string) string {
	return fmt.Sprintf(`COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', %[1]s.last_name, %[1]s.first_name)), ''), NULLIF(%[1]s.company_name, ''), %[1]s.email, '')`, alias)
}

// Employees — показатели по сотрудникам (id 0 — «без ответственного»).
func (r *AnalyticsRepository) Employees(ctx context.Context, f AnalyticsFilter) ([]AnalyticsRow, error) {
	by, err := r.breakdown(ctx, f, true)
	if err != nil {
		return nil, err
	}
	ids := make([]int, 0, len(by))
	for id := range by {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		args := make([]any, len(ids))
		ph := make([]string, len(ids))
		for i, id := range ids {
			args[i] = id
			ph[i] = fmt.Sprintf("$%d", i+1)
		}
		rs, err := r.db.QueryContext(ctx, `SELECT u.id, `+userDisplayName("u")+`, COALESCE(ro.name, ''), COALESCE(br.name, ''), COALESCE(u.branch_id, 0)
			FROM users u LEFT JOIN roles ro ON ro.id = u.role_id LEFT JOIN branches br ON br.id = u.branch_id
			WHERE u.id IN (`+strings.Join(ph, ",")+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("employees names: %w", err)
		}
		for rs.Next() {
			var id int
			var name, role, branch string
			var branchID int
			if err := rs.Scan(&id, &name, &role, &branch, &branchID); err != nil {
				rs.Close()
				return nil, err
			}
			if f.OnlyBranchStaff && f.BranchID != nil && branchID != *f.BranchID {
				delete(by, id)
				continue
			}
			if x := by[id]; x != nil {
				x.Name, x.Role, x.Branch = name, role, branch
			}
		}
		rs.Close()
	}
	if x := by[0]; x != nil {
		x.Name = "Без ответственного"
	}
	return sortedRows(by), nil
}

// Branches — показатели по филиалам (id 0 — «филиал не указан»).
func (r *AnalyticsRepository) Branches(ctx context.Context, f AnalyticsFilter) ([]AnalyticsRow, error) {
	by, err := r.breakdown(ctx, f, false)
	if err != nil {
		return nil, err
	}
	rs, err := r.db.QueryContext(ctx, `SELECT id, name FROM branches`)
	if err != nil {
		return nil, err
	}
	for rs.Next() {
		var id int
		var name string
		if err := rs.Scan(&id, &name); err != nil {
			rs.Close()
			return nil, err
		}
		if x := by[id]; x != nil {
			x.Name = name
		}
	}
	rs.Close()
	if x := by[0]; x != nil {
		x.Name = "Филиал не указан"
	}
	return sortedRows(by), nil
}

func sortedRows(by map[int]*AnalyticsRow) []AnalyticsRow {
	out := make([]AnalyticsRow, 0, len(by))
	for _, x := range by {
		out = append(out, *x)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.ID == 0) != (b.ID == 0) {
			return b.ID == 0
		}
		if a.WonAmount != b.WonAmount {
			return a.WonAmount > b.WonAmount
		}
		if a.Deals != b.Deals {
			return a.Deals > b.Deals
		}
		if a.Leads != b.Leads {
			return a.Leads > b.Leads
		}
		return a.Name < b.Name
	})
	return out
}

// ---- направления и время обращений ----

type AnalyticsCount struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

// Countries — куда хотят поехать (страна из брифа лида), топ-10.
func (r *AnalyticsRepository) Countries(ctx context.Context, f AnalyticsFilter) ([]AnalyticsCount, error) {
	b := &q{}
	rows, err := r.db.QueryContext(ctx, `
		SELECT INITCAP(LOWER(BTRIM(l.brief_country))) AS c, COUNT(*)`+leadFrom+`
		WHERE `+b.where(f, leadCols, leadBase, "NULLIF(BTRIM(l.brief_country), '') IS NOT NULL")+`
		GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 10`, b.args...)
	if err != nil {
		return nil, fmt.Errorf("countries: %w", err)
	}
	defer rows.Close()
	out := []AnalyticsCount{}
	for rows.Next() {
		var c AnalyticsCount
		if err := rows.Scan(&c.Name, &c.Count); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Heatmap — обращения по дням недели (0 = пн) и часам, по Астане.
func (r *AnalyticsRepository) Heatmap(ctx context.Context, f AnalyticsFilter) ([7][24]int64, error) {
	var grid [7][24]int64
	b := &q{}
	rows, err := r.db.QueryContext(ctx, `
		SELECT (EXTRACT(ISODOW FROM l.created_at AT TIME ZONE 'Asia/Almaty')::int - 1),
		       EXTRACT(HOUR FROM l.created_at AT TIME ZONE 'Asia/Almaty')::int, COUNT(*)`+leadFrom+`
		WHERE `+b.where(f, leadCols, leadBase)+` GROUP BY 1, 2`, b.args...)
	if err != nil {
		return grid, fmt.Errorf("heatmap: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d, h int
		var n int64
		if err := rows.Scan(&d, &h, &n); err != nil {
			return grid, err
		}
		if d >= 0 && d < 7 && h >= 0 && h < 24 {
			grid[d][h] = n
		}
	}
	return grid, rows.Err()
}

// ---- справочники для фильтров ----

type AnalyticsOption struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	BranchID int    `json:"branch_id,omitempty"`
	Role     string `json:"role,omitempty"`
}

type AnalyticsOptions struct {
	Branches []AnalyticsOption `json:"branches"`
	Users    []AnalyticsOption `json:"users"`
	Funnels  []AnalyticsOption `json:"funnels"`
	Sources  []string          `json:"sources"`
}

// UserBranchID — филиал сотрудника (0 — не назначен).
func (r *AnalyticsRepository) UserBranchID(ctx context.Context, userID int) (int, error) {
	var id int
	err := r.db.QueryRowContext(ctx, `SELECT COALESCE(branch_id, 0) FROM users WHERE id = $1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// Options — списки для фильтров; branchID > 0 — только этот филиал и его
// сотрудники.
func (r *AnalyticsRepository) Options(ctx context.Context, branchID int) (*AnalyticsOptions, error) {
	o := &AnalyticsOptions{Branches: []AnalyticsOption{}, Users: []AnalyticsOption{}, Funnels: []AnalyticsOption{}, Sources: []string{}}
	scan := func(query string, dst *[]AnalyticsOption, withExtra bool, args ...any) error {
		rs, err := r.db.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var x AnalyticsOption
			if withExtra {
				if err := rs.Scan(&x.ID, &x.Name, &x.BranchID, &x.Role); err != nil {
					return err
				}
			} else if err := rs.Scan(&x.ID, &x.Name); err != nil {
				return err
			}
			*dst = append(*dst, x)
		}
		return rs.Err()
	}
	if err := scan(`SELECT id, name FROM branches WHERE is_active AND ($1 = 0 OR id = $1) ORDER BY name`, &o.Branches, false, branchID); err != nil {
		return nil, err
	}
	// Сотрудники, которые ведут клиентов: без кадров и офис-менеджера.
	if err := scan(`SELECT u.id, `+userDisplayName("u")+`, COALESCE(u.branch_id, 0), COALESCE(ro.name, '')
		FROM users u LEFT JOIN roles ro ON ro.id = u.role_id
		WHERE u.is_active AND COALESCE(ro.code, '') NOT IN ('hr', 'legal') AND ($1 = 0 OR u.branch_id = $1)
		ORDER BY 2`, &o.Users, true, branchID); err != nil {
		return nil, err
	}
	if err := scan(`SELECT id, name FROM funnels WHERE is_active ORDER BY sort_order, id`, &o.Funnels, false); err != nil {
		return nil, err
	}
	rs, err := r.db.QueryContext(ctx, `SELECT DISTINCT `+sourceExpr("source")+` FROM leads WHERE deleted_at IS NULL ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var s string
		if err := rs.Scan(&s); err != nil {
			return nil, err
		}
		o.Sources = append(o.Sources, s)
	}
	return o, rs.Err()
}
