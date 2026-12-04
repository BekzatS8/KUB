-- Роль «Юрист» переименована в «Офис-менеджер» (замечание 04.12.2026); код роли legal прежний.
UPDATE roles SET name = 'Офис-менеджер' WHERE code = 'legal';

-- Мессенджер в меню офис-менеджера: право было во встроенной матрице прав,
-- но не в базе, из которой меню берёт права.
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT r.id, p.id, 'department'
FROM roles r
JOIN permissions p ON p.code = 'messenger.view'
WHERE r.code = 'legal'
ON CONFLICT (role_id, permission_id) DO NOTHING;
