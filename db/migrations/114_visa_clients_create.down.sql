DELETE FROM role_permissions
WHERE role_id = (SELECT id FROM roles WHERE code = 'visa')
  AND permission_id = (SELECT id FROM permissions WHERE code = 'clients.create');
