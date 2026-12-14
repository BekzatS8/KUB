-- 119_document_blanks_1214.down.sql
-- Убирает встроенные кадровые бланки, которыми ещё не пользовались, и новые
-- связи документов с отделами.
DELETE FROM hr_document_templates t
WHERE t.file_key LIKE 'builtin/hr/%'
  AND NOT EXISTS (SELECT 1 FROM documents d WHERE d.hr_template_id = t.id);
DELETE FROM document_template_departments
WHERE doc_type IN ('contract_paid_25x4', 'third_party_payment', 'receipt_cash_loan');
DELETE FROM kub_seed_marks WHERE name = 'doc_departments_1214';
