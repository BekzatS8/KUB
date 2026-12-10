-- Отдел сопровождения (код visa) добавляет клиентов сам (замечание 10.12.2026).
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT r.id, p.id, 'department'
FROM roles r
JOIN permissions p ON p.code = 'clients.create'
WHERE r.code = 'visa'
ON CONFLICT DO NOTHING;
