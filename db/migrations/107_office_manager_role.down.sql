UPDATE roles SET name = 'Юрист' WHERE code = 'legal';
DELETE FROM role_permissions
WHERE role_id = (SELECT id FROM roles WHERE code = 'legal')
  AND permission_id = (SELECT id FROM permissions WHERE code = 'messenger.view');
