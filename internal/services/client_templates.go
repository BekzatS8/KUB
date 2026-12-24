package services

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"turcompany/internal/models"
	"turcompany/internal/storage"
)

// ClientTemplateLibrary — шаблоны документов клиентов, которыми управляют из
// настроек CRM, без программиста (замечания 13.12.2026):
//   - загрузить новый бланк (новый тип документа);
//   - заменить бланк встроенного шаблона новой редакцией или вернуть исходный;
//   - переименовать или скрыть шаблон.
//
// Файлы лежат в хранилище (S3/диск), а для генерации раскладываются в
// каталог загруженных шаблонов (docx.DocxGenerator.UploadedTemplatesDir).
// Описание типов — слой поверх реестра из кода (setTemplateOverlay).
type ClientTemplateLibrary struct {
	db    *sql.DB
	store storage.Storage
	dir   string
}

func NewClientTemplateLibrary(db *sql.DB, store storage.Storage, dir string) *ClientTemplateLibrary {
	return &ClientTemplateLibrary{db: db, store: store, dir: dir}
}

// ClientTemplateInfo — строка списка шаблонов в настройках.
type ClientTemplateInfo struct {
	Code         string    `json:"code"`
	Title        string    `json:"title"`
	BuiltinTitle string    `json:"builtin_title,omitempty"`
	Builtin      bool      `json:"builtin"`
	Custom       bool      `json:"custom"`
	Uploaded     bool      `json:"uploaded"`
	Hidden       bool      `json:"hidden"`
	OriginalName string    `json:"original_name,omitempty"`
	Placeholders []string  `json:"placeholders"`
	UnknownKeys  []string  `json:"unknown_keys"`
	Departments  []string  `json:"departments"`
	UpdatedAt    time.Time `json:"updated_at,omitempty"`
}

type clientTemplateRow struct {
	code, title, fileKey, originalName string
	custom, hidden                     bool
	updatedAt                          time.Time
}

var (
	ErrTemplateNotFound = errors.New("template not found")
	templateCodeRe      = regexp.MustCompile(`^[a-z0-9_]{2,64}$`)
)

// TemplateValidationError — понятная пользователю ошибка.
type TemplateValidationError struct{ Msg string }

func (e *TemplateValidationError) Error() string { return e.Msg }

func tplInvalid(msg string) error { return &TemplateValidationError{Msg: msg} }

func (l *ClientTemplateLibrary) rows(ctx context.Context) ([]clientTemplateRow, error) {
	rs, err := l.db.QueryContext(ctx, `
		SELECT code, title, COALESCE(file_key, ''), original_name, is_custom, is_hidden, updated_at
		FROM client_doc_templates ORDER BY code`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []clientTemplateRow{}
	for rs.Next() {
		var r clientTemplateRow
		if err := rs.Scan(&r.code, &r.title, &r.fileKey, &r.originalName, &r.custom, &r.hidden, &r.updatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rs.Err()
}

// localName — имя файла бланка в каталоге загруженных шаблонов. В имени —
// время изменения: новая редакция не путается со старой.
func localName(r clientTemplateRow) string {
	return fmt.Sprintf("uploaded_%s_%d.docx", r.code, r.updatedAt.UnixNano())
}

// materialize кладёт бланк из хранилища в каталог шаблонов (если его там нет).
func (l *ClientTemplateLibrary) materialize(ctx context.Context, r clientTemplateRow) (string, error) {
	name := localName(r)
	path := filepath.Join(l.dir, name)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	src, _, err := l.store.Open(ctx, r.fileKey)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", r.fileKey, err)
	}
	defer src.Close()
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, src); err != nil {
		f.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return path, os.Rename(tmp, path)
}

var placeholderRe = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_]+)\s*\}\}`)

// docxPlaceholderKeys — коды {{KEY}} в документе Word (с учётом того, что
// Word дробит текст на куски: сначала собираем текст абзацев без разметки).
func docxPlaceholderKeys(content []byte) ([]string, error) {
	zr, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return nil, tplInvalid("Файл не похож на документ Word (.docx)")
	}
	seen := map[string]bool{}
	hasDocument := false
	tagRe := regexp.MustCompile(`<[^>]+>`)
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "word/") || !strings.HasSuffix(f.Name, ".xml") {
			continue
		}
		if f.Name == "word/document.xml" {
			hasDocument = true
		}
		rc, err := f.Open()
		if err != nil {
			return nil, tplInvalid("Не удалось прочитать документ Word")
		}
		data, err := io.ReadAll(io.LimitReader(rc, 50<<20))
		rc.Close()
		if err != nil {
			return nil, tplInvalid("Не удалось прочитать документ Word")
		}
		text := tagRe.ReplaceAllString(string(data), "")
		for _, m := range placeholderRe.FindAllStringSubmatch(text, -1) {
			seen[m[1]] = true
		}
	}
	if !hasDocument {
		return nil, tplInvalid("Файл не похож на документ Word (.docx)")
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}

// knownPlaceholderKeys — поля, которые CRM заполняет сама из карточки клиента
// и сделки. Остальные коды шаблона менеджер вводит при создании документа.
func knownPlaceholderKeys() map[string]bool {
	birth := time.Date(1990, 1, 2, 0, 0, 0, 0, time.UTC)
	branch := 1
	client := &models.Client{
		ID: 1, ClientType: models.ClientTypeIndividual, DisplayName: "Иванов Иван Иванович",
		LastName: "Иванов", FirstName: "Иван", MiddleName: "Иванович", IIN: "900102300123",
		PrimaryPhone: "+77001234567", PrimaryEmail: "a@b.kz", Address: "Шымкент", IDNumber: "012345678",
		PassportNumber: "N1234567", PassportSeries: "N", Country: "Корея", BirthDate: &birth,
		RegistrationAddress: "Шымкент", ActualAddress: "Шымкент", BranchID: &branch,
	}
	deal := &models.Deals{ID: 1, ClientID: 1, Amount: 1000000, Prepayment: 300000, Currency: "KZT", CreatedAt: time.Now()}
	ph := buildClientPlaceholders(client, deal, map[string]string{}, time.Now())
	known := make(map[string]bool, len(ph))
	for k := range ph {
		known[k] = true
	}
	for _, k := range formPlaceholderKeys() {
		known[k] = true
	}
	return known
}

func unknownKeys(keys []string, known map[string]bool, declared []ExtraKeySpec) []string {
	dec := map[string]bool{}
	for _, e := range declared {
		dec[e.Key] = true
	}
	out := []string{}
	for _, k := range keys {
		if !known[k] && !dec[k] {
			out = append(out, k)
		}
	}
	return out
}

// Load перечитывает настройки шаблонов и обновляет реестр. Вызывать при
// запуске и после каждого изменения.
func (l *ClientTemplateLibrary) Load(ctx context.Context) error {
	rows, err := l.rows(ctx)
	if err != nil {
		return err
	}
	known := knownPlaceholderKeys()
	specs := map[string]DocumentTypeSpec{}
	hidden := map[string]bool{}
	for _, r := range rows {
		if r.hidden {
			hidden[r.code] = true
		}
		builtin, isBuiltin := builtinDocumentTypeSpec(r.code)
		if !isBuiltin && !r.custom {
			continue
		}
		spec := builtin
		if r.fileKey != "" {
			path, err := l.materialize(ctx, r)
			if err != nil {
				log.Printf("[templates] %s: %v", r.code, err)
				continue
			}
			content, err := os.ReadFile(path)
			if err != nil {
				log.Printf("[templates] %s: %v", r.code, err)
				continue
			}
			keys, err := docxPlaceholderKeys(content)
			if err != nil {
				log.Printf("[templates] %s: %v", r.code, err)
				continue
			}
			name := filepath.Base(path)
			if !isBuiltin {
				spec = mkDocx(r.code, r.title, name,
					[]DocumentFieldRequirement{{Key: "full_name", Scope: FieldScopeClient, Required: true}}, nil, nil)
				spec.Custom = true
			} else {
				spec.TemplateFile = name
				if spec.LegalTemplate != "" {
					spec.LegalTemplate = name
				}
			}
			extras := append([]ExtraKeySpec{}, spec.ExtraKeys...)
			spec.AskKeys = unknownKeys(keys, known, spec.ExtraKeys)
			keepFormForBlank(&spec, keys)
			for _, k := range spec.AskKeys {
				extras = append(extras, optional(k))
			}
			spec.ExtraKeys = extras
			spec.Placeholders = keys
			spec.Uploaded = true
		}
		if strings.TrimSpace(r.title) != "" {
			spec.TitleRU = strings.TrimSpace(r.title)
		}
		specs[r.code] = spec
	}
	setTemplateOverlay(specs, hidden)
	return nil
}

// List — все шаблоны клиентов для настроек: встроенные и загруженные,
// включая скрытые.
func (l *ClientTemplateLibrary) List(ctx context.Context, deptRepo TemplateDeptRepo) ([]ClientTemplateInfo, error) {
	rows, err := l.rows(ctx)
	if err != nil {
		return nil, err
	}
	byCode := map[string]clientTemplateRow{}
	for _, r := range rows {
		byCode[r.code] = r
	}
	mapping := map[string][]string{}
	if deptRepo != nil {
		if m, err := deptRepo.List(ctx); err == nil {
			mapping = m
		}
	}
	known := knownPlaceholderKeys()
	out := []ClientTemplateInfo{}
	for _, spec := range allDocumentTypeSpecs() {
		builtin, isBuiltin := builtinDocumentTypeSpec(spec.DocType)
		r := byCode[spec.DocType]
		info := ClientTemplateInfo{
			Code: spec.DocType, Title: spec.TitleRU, Builtin: isBuiltin, Custom: spec.Custom,
			Uploaded: spec.Uploaded, Hidden: spec.Hidden, OriginalName: r.originalName,
			Placeholders: spec.Placeholders, UnknownKeys: []string{}, Departments: mapping[spec.DocType],
			UpdatedAt: r.updatedAt,
		}
		if isBuiltin {
			info.BuiltinTitle = builtin.TitleRU
		}
		if spec.Uploaded {
			info.UnknownKeys = unknownKeys(spec.Placeholders, known, nil)
		}
		if info.Placeholders == nil {
			info.Placeholders = []string{}
		}
		if info.Departments == nil {
			info.Departments = []string{}
		}
		out = append(out, info)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Hidden != out[j].Hidden {
			return !out[i].Hidden
		}
		return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title)
	})
	return out, nil
}

var translit = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e", 'ж': "zh", 'з': "z", 'и': "i",
	'й': "y", 'к': "k", 'л': "l", 'м': "m", 'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t",
	'у': "u", 'ф': "f", 'х': "h", 'ц': "c", 'ч': "ch", 'ш': "sh", 'щ': "sch", 'ъ': "", 'ы': "y", 'ь': "",
	'э': "e", 'ю': "yu", 'я': "ya", 'ә': "a", 'ғ': "g", 'қ': "k", 'ң': "n", 'ө': "o", 'ұ': "u", 'ү': "u",
	'һ': "h", 'і': "i",
}

// codeFromTitle — код типа документа из названия: «Договор на обучение» →
// dogovor_na_obuchenie.
func codeFromTitle(title string) string {
	var b strings.Builder
	lastUnderscore := true
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			lastUnderscore = false
		case translit[r] != "" || (r >= 'а' && r <= 'я'):
			b.WriteString(translit[r])
			lastUnderscore = false
		case unicode.IsSpace(r) || r == '-' || r == '_' || r == '%' || r == '+' || r == '/':
			if !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
		}
	}
	code := strings.Trim(b.String(), "_")
	if len(code) > 50 {
		code = strings.TrimRight(code[:50], "_")
	}
	if len(code) < 2 {
		code = "template"
	}
	return code
}

func (l *ClientTemplateLibrary) codeTaken(ctx context.Context, code string) (bool, error) {
	if _, ok := builtinDocumentTypeSpec(code); ok {
		return true, nil
	}
	var exists bool
	err := l.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM client_doc_templates WHERE code = $1)`, code).Scan(&exists)
	return exists, err
}

const clientTemplateMaxBytes = 20 << 20

// Upload — загрузить бланк. code == "" — новый шаблон (код из названия);
// code встроенного или загруженного шаблона — новая редакция его бланка.
func (l *ClientTemplateLibrary) Upload(ctx context.Context, code, title, originalName string, content []byte, userID int) (string, error) {
	if len(content) == 0 {
		return "", tplInvalid("Пустой файл")
	}
	if len(content) > clientTemplateMaxBytes {
		return "", tplInvalid("Шаблон — не больше 20 МБ")
	}
	if !strings.EqualFold(filepath.Ext(originalName), ".docx") {
		return "", tplInvalid("Шаблон — документ Word в формате .docx")
	}
	if _, err := docxPlaceholderKeys(content); err != nil {
		return "", err
	}
	title = strings.Join(strings.Fields(title), " ")
	code = strings.ToLower(strings.TrimSpace(code))
	isNew := code == ""
	if isNew {
		if title == "" {
			title = strings.TrimSuffix(filepath.Base(originalName), filepath.Ext(originalName))
		}
		base := codeFromTitle(title)
		code = base
		for i := 2; ; i++ {
			taken, err := l.codeTaken(ctx, code)
			if err != nil {
				return "", err
			}
			if !taken {
				break
			}
			code = fmt.Sprintf("%s_%d", base, i)
		}
	} else {
		if !templateCodeRe.MatchString(code) {
			return "", tplInvalid("Неверный код шаблона")
		}
		if _, ok := GetDocumentTypeSpec(code); !ok {
			return "", ErrTemplateNotFound
		}
	}
	if len([]rune(title)) > 200 {
		return "", tplInvalid("Название — не длиннее 200 символов")
	}
	_, isBuiltin := builtinDocumentTypeSpec(code)
	key := fmt.Sprintf("templates/clients/%s_%d.docx", code, time.Now().UnixNano())
	if err := l.store.Save(ctx, bytes.NewReader(content), key); err != nil {
		return "", fmt.Errorf("save template: %w", err)
	}
	if _, err := l.db.ExecContext(ctx, `
		INSERT INTO client_doc_templates (code, title, is_custom, file_key, original_name, uploaded_by, updated_at)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, 0), NOW())
		ON CONFLICT (code) DO UPDATE SET
			title = CASE WHEN EXCLUDED.title <> '' THEN EXCLUDED.title ELSE client_doc_templates.title END,
			file_key = EXCLUDED.file_key, original_name = EXCLUDED.original_name,
			uploaded_by = EXCLUDED.uploaded_by, updated_at = NOW()`,
		code, title, !isBuiltin, key, filepath.Base(originalName), userID); err != nil {
		_ = l.store.Delete(ctx, key)
		return "", fmt.Errorf("save template row: %w", err)
	}
	// Прежний бланк в хранилище не удаляем: к нему можно вернуться вручную.
	return code, l.Load(ctx)
}

// Update — переименовать или скрыть/вернуть шаблон.
func (l *ClientTemplateLibrary) Update(ctx context.Context, code string, title *string, hidden *bool) error {
	code = strings.ToLower(strings.TrimSpace(code))
	if _, ok := GetDocumentTypeSpec(code); !ok {
		return ErrTemplateNotFound
	}
	t := ""
	if title != nil {
		t = strings.Join(strings.Fields(*title), " ")
		if len([]rune(t)) > 200 {
			return tplInvalid("Название — не длиннее 200 символов")
		}
		if t == "" {
			if _, isBuiltin := builtinDocumentTypeSpec(code); !isBuiltin {
				return tplInvalid("Укажите название")
			}
		}
	}
	if _, err := l.db.ExecContext(ctx, `
		INSERT INTO client_doc_templates (code, title, is_hidden, updated_at)
		VALUES ($1, COALESCE($2, ''), COALESCE($3, FALSE), NOW())
		ON CONFLICT (code) DO UPDATE SET
			title = COALESCE($2, client_doc_templates.title),
			is_hidden = COALESCE($3, client_doc_templates.is_hidden)`,
		code, nullableTitle(title, t), hidden); err != nil {
		return err
	}
	return l.Load(ctx)
}

func nullableTitle(p *string, v string) any {
	if p == nil {
		return nil
	}
	return v
}

// ResetFile — вернуть встроенному шаблону исходный бланк из программы.
func (l *ClientTemplateLibrary) ResetFile(ctx context.Context, code string) error {
	code = strings.ToLower(strings.TrimSpace(code))
	if _, ok := builtinDocumentTypeSpec(code); !ok {
		return tplInvalid("У загруженного шаблона нет исходного бланка — его можно скрыть")
	}
	if _, err := l.db.ExecContext(ctx, `
		UPDATE client_doc_templates SET file_key = NULL, original_name = '', updated_at = NOW() WHERE code = $1`, code); err != nil {
		return err
	}
	return l.Load(ctx)
}

// TemplateFilePath — текущий бланк шаблона на диске (для скачивания).
func (l *ClientTemplateLibrary) TemplateFilePath(code, builtinDir string) (string, string, error) {
	spec, ok := GetDocumentTypeSpec(code)
	if !ok {
		return "", "", ErrTemplateNotFound
	}
	if spec.Format != DocumentFormatDOCX {
		return "", "", tplInvalid("Этот шаблон не в формате Word")
	}
	name := filepath.Base(spec.TemplateFile)
	if spec.Uploaded {
		return filepath.Join(l.dir, name), spec.TitleRU + ".docx", nil
	}
	return filepath.Join(builtinDir, name), spec.TitleRU + ".docx", nil
}

// KnownClientPlaceholderKeys — коды, которые CRM подставляет сама (для
// подсказки в Настройках → Шаблоны документов).
func KnownClientPlaceholderKeys() []string {
	known := knownPlaceholderKeys()
	out := make([]string, 0, len(known))
	for k := range known {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
