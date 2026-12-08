-- Отдел сопровождения (роль visa) видит сделки своего отдела и филиала —
-- только просмотр (решение 08.12.2026). Меню и интерфейс берут права отсюда.
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT r.id, p.id, 'department'
FROM roles r
JOIN permissions p ON p.code = 'deals.view'
WHERE r.code = 'visa'
ON CONFLICT (role_id, permission_id) DO NOTHING;
