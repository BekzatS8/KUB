package repositories

import (
	"github.com/lib/pq"

	"turcompany/internal/models"
)

// FillOwnerNames проставляет ФИО ответственного менеджера в списке клиентов
// одним запросом (колонка «Ответственный», замечание 02.12.2026). Ошибка
// выборки не ломает список — колонка просто останется пустой.
func (r *ClientRepository) FillOwnerNames(items []*models.Client) {
	ids := make([]int64, 0, len(items))
	seen := map[int]bool{}
	for _, c := range items {
		if c != nil && c.OwnerID > 0 && !seen[c.OwnerID] {
			seen[c.OwnerID] = true
			ids = append(ids, int64(c.OwnerID))
		}
	}
	if len(ids) == 0 {
		return
	}
	rows, err := r.db.Query(`
		SELECT id, COALESCE(NULLIF(BTRIM(CONCAT_WS(' ', last_name, first_name, middle_name)), ''), email, '')
		FROM users WHERE id = ANY($1)`, pq.Array(ids))
	if err != nil {
		return
	}
	defer rows.Close()
	names := map[int]string{}
	for rows.Next() {
		var id int
		var name string
		if rows.Scan(&id, &name) == nil {
			names[id] = name
		}
	}
	for _, c := range items {
		if c != nil {
			c.OwnerName = names[c.OwnerID]
		}
	}
}
