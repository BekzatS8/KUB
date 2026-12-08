package repositories

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"turcompany/internal/models"
)

type UserRepository interface {
	Create(user *models.User) error
	GetByID(id int) (*models.User, error)
	Update(user *models.User) error
	ApplyUserPatch(userID int, patch *models.UserApprovalUpdatePayload) error
	Delete(id int) error
	List(limit, offset int) ([]*models.User, error)
	GetByEmail(email string) (*models.User, error)
	GetAuthByEmail(email string) (*models.User, error)
	GetCount() (int, error)
	GetCountByRole(roleID int) (int, error)
	UpdateProfile(userID int, profile *models.User) error
	UpdateAvatar(userID int, avatarURL, avatarPath, originalPath string) error
	UpdateAvatarCrop(userID int, cropX, cropY, cropScale, cropSize *float64) error
	DeleteAvatar(userID int) error
	UpdatePassword(userID int, passwordHash string) error
	GetPasswordHash(userID int) (string, error)
	UpdateRefresh(userID int, token string, expiresAt time.Time) error
	RotateRefresh(oldToken, newToken string, newExpiresAt time.Time) (*models.User, error)
	ClearRefresh(userID int) error
	GetByRefreshToken(token string) (*models.User, error)
	VerifyUser(userID int) error
	UpdateTelegramLink(userID int, chatID int64, enable bool) error
	GetByIDSimple(id int) (*models.User, error)
	GetAccountStatus(id int) (isActive bool, isVerified bool, err error)
	GetDepartmentIDByCode(code string) (*int, error)
	GetTelegramSettings(ctx context.Context, userID int64) (chatID int64, notify bool, err error)
	GetByChatID(ctx context.Context, chatID int64) (*models.User, error)
}

type userRepository struct{ DB *sql.DB }

func NewUserRepository(db *sql.DB) UserRepository { return &userRepository{DB: db} }

func (r *userRepository) Create(user *models.User) error {
	const q = `
		INSERT INTO users (
			company_name, bin_iin, first_name, last_name, middle_name, position,
			email, password_hash, role_id, branch_id, is_active,
			phone, internal_phone, address, extra_info, avatar_url, avatar_path, avatar_original_path,
			avatar_crop_x, avatar_crop_y, avatar_crop_scale, avatar_crop_size,
			is_verified, verified_at,
			refresh_token, refresh_expires_at, department_id, updated_at
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,NULL,NULL,$25,NOW())
		RETURNING id
	`
	isActive := user.IsActive
	if !user.IsActiveSet && !isActive {
		isActive = true
	}
	return r.DB.QueryRow(q,
		user.CompanyName, user.BinIin,
		nullableString(user.FirstName), nullableString(user.LastName), nullableString(user.MiddleName), nullableString(user.Position),
		user.Email, user.PasswordHash, user.RoleID, user.BranchID, isActive,
		nullableString(user.Phone), nullableString(user.InternalPhone), nullableString(user.Address), nullableString(user.ExtraInfo),
		nullableString(user.AvatarURL), nullableString(user.AvatarPath), nullableString(user.AvatarOriginalPath),
		user.AvatarCropX, user.AvatarCropY, user.AvatarCropScale, user.AvatarCropSize,
		user.IsVerified, user.VerifiedAt,
		user.DepartmentID,
	).Scan(&user.ID)
}

func (r *userRepository) GetByID(id int) (*models.User, error) {
	const q = `
		SELECT
			id, company_name, bin_iin, first_name, last_name, middle_name, position,
			email, password_hash, role_id, branch_id, department_id, is_active,
			refresh_token, refresh_expires_at, refresh_revoked,
			phone, internal_phone, address, extra_info, avatar_url, avatar_path, avatar_original_path,
			avatar_crop_x, avatar_crop_y, avatar_crop_scale, avatar_crop_size,
			is_verified, verified_at, updated_at,
			COALESCE(telegram_chat_id,0), COALESCE(notify_tasks_telegram,TRUE)
		FROM users WHERE id=$1
	`
	u, d := &models.User{}, &userDBFields{}
	if err := r.DB.QueryRow(q, id).Scan(d.dest(u)...); err != nil {
		return nil, err
	}
	d.apply(u)
	return u, nil
}

func (r *userRepository) Update(user *models.User) error {
	const q = `
		UPDATE users SET
			company_name=$1, bin_iin=$2, first_name=$3, last_name=$4, middle_name=$5, position=$6,
			email=$7, password_hash=$8, role_id=$9, branch_id=$10, department_id=$11, is_active=$12,
			phone=$13, internal_phone=$14, address=$15, extra_info=$16, avatar_url=$17, avatar_path=$18, avatar_original_path=$19,
			avatar_crop_x=$20, avatar_crop_y=$21, avatar_crop_scale=$22, avatar_crop_size=$23,
			is_verified=$24, verified_at=$25, updated_at=NOW()
		WHERE id=$26
	`
	_, err := r.DB.Exec(q,
		user.CompanyName, user.BinIin,
		nullableString(user.FirstName), nullableString(user.LastName), nullableString(user.MiddleName), nullableString(user.Position),
		user.Email, user.PasswordHash, user.RoleID, user.BranchID, user.DepartmentID, user.IsActive,
		nullableString(user.Phone), nullableString(user.InternalPhone), nullableString(user.Address), nullableString(user.ExtraInfo),
		nullableString(user.AvatarURL), nullableString(user.AvatarPath), nullableString(user.AvatarOriginalPath),
		user.AvatarCropX, user.AvatarCropY, user.AvatarCropScale, user.AvatarCropSize,
		user.IsVerified, user.VerifiedAt,
		user.ID,
	)
	return err
}

func (r *userRepository) ApplyUserPatch(userID int, patch *models.UserApprovalUpdatePayload) error {
	const q = `
		UPDATE users SET
			first_name  = CASE WHEN $1 <> '' THEN $1::text ELSE first_name END,
			last_name   = CASE WHEN $2 <> '' THEN $2::text ELSE last_name END,
			middle_name = CASE WHEN $3 <> '' THEN $3::text ELSE middle_name END,
			phone       = CASE WHEN $4 <> '' THEN $4::text ELSE phone END,
			address     = CASE WHEN $5 <> '' THEN $5::text ELSE address END,
			extra_info  = CASE WHEN $6 <> '' THEN $6::text ELSE extra_info END,
			bin_iin     = CASE WHEN $7 <> '' THEN $7::text ELSE bin_iin END,
			updated_at  = NOW()
		WHERE id = $8
	`
	_, err := r.DB.Exec(q,
		patch.FirstName, patch.LastName, patch.MiddleName,
		patch.Phone, patch.Address, patch.ExtraInfo, patch.BinIin,
		userID,
	)
	return err
}

func (r *userRepository) Delete(id int) error {
	if _, err := r.DB.Exec(`UPDATE user_refresh_tokens SET revoked=TRUE WHERE user_id=$1`, id); err != nil {
		return err
	}
	const q = `
		UPDATE users
		SET is_active=FALSE,
			refresh_token=NULL,
			refresh_expires_at=NULL,
			refresh_revoked=TRUE,
			telegram_chat_id=NULL,
			notify_tasks_telegram=FALSE,
			email=CASE
				WHEN email LIKE 'deleted-user-%@deleted.local' THEN email
				ELSE 'deleted-user-' || id::text || '-' || EXTRACT(EPOCH FROM NOW())::bigint::text || '@deleted.local'
			END
		WHERE id=$1
	`
	_, err := r.DB.Exec(q, id)
	return err
}

func (r *userRepository) UpdatePassword(userID int, passwordHash string) error {
	if _, err := r.DB.Exec(`UPDATE user_refresh_tokens SET revoked=TRUE WHERE user_id=$1`, userID); err != nil {
		return err
	}
	_, err := r.DB.Exec(`UPDATE users SET password_hash=$1, refresh_token=NULL, refresh_expires_at=NULL, refresh_revoked=TRUE WHERE id=$2`, passwordHash, userID)
	return err
}

// GetPasswordHash возвращает bcrypt-хеш пользователя по id — нужен для проверки
// текущего пароля при самостоятельной смене (GetByID хеш не отдаёт).
func (r *userRepository) GetPasswordHash(userID int) (string, error) {
	var hash string
	err := r.DB.QueryRow(`SELECT password_hash FROM users WHERE id=$1`, userID).Scan(&hash)
	return hash, err
}

func (r *userRepository) List(limit, offset int) ([]*models.User, error) {
	return r.ListWithStatus(UserStatusActive, limit, offset)
}

// User list status filters (ТЗ 04.07.2026, п.7.2): blocked and deleted users
// must stay visible in their own lists instead of vanishing.
const (
	UserStatusActive  = "active"
	UserStatusBlocked = "blocked"
	UserStatusDeleted = "deleted"
	UserStatusAll     = "all"
)

// deletedUserEmailPattern matches the mangled e-mail assigned on soft delete
// (see Delete): 'deleted-user-<id>-<ts>@deleted.local'.
const deletedUserEmailPattern = `deleted-user-%@deleted.local`

func userStatusWhere(status string) string {
	switch status {
	case UserStatusBlocked:
		return `COALESCE(is_active, TRUE) = FALSE AND email NOT LIKE '` + deletedUserEmailPattern + `'`
	case UserStatusDeleted:
		return `email LIKE '` + deletedUserEmailPattern + `'`
	case UserStatusAll:
		return `1=1`
	default: // active
		return `COALESCE(is_active, TRUE) = TRUE AND email NOT LIKE '` + deletedUserEmailPattern + `'`
	}
}

func (r *userRepository) ListWithStatus(status string, limit, offset int) ([]*models.User, error) {
	q := `
		SELECT
			id, company_name, bin_iin, first_name, last_name, middle_name, position,
			email, '' as password_hash, role_id, branch_id, department_id, is_active,
			NULL as refresh_token, NULL as refresh_expires_at, FALSE as refresh_revoked,
			phone, internal_phone, address, extra_info, avatar_url, avatar_path, avatar_original_path,
			avatar_crop_x, avatar_crop_y, avatar_crop_scale, avatar_crop_size,
			is_verified, verified_at, updated_at,
			COALESCE(telegram_chat_id,0), COALESCE(notify_tasks_telegram,TRUE)
		FROM users
		WHERE ` + userStatusWhere(status) + `
		ORDER BY id
		LIMIT $1 OFFSET $2
	`
	rows, err := r.DB.Query(q, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := make([]*models.User, 0)
	for rows.Next() {
		u, d := &models.User{}, &userDBFields{}
		if err := rows.Scan(d.dest(u)...); err != nil {
			return nil, err
		}
		d.apply(u)
		res = append(res, u)
	}
	return res, rows.Err()
}

func (r *userRepository) GetByEmail(email string) (*models.User, error) {
	const q = `
		SELECT
			id, company_name, bin_iin, first_name, last_name, middle_name, position,
			email, password_hash, role_id, branch_id, department_id, is_active,
			refresh_token, refresh_expires_at, refresh_revoked,
			phone, internal_phone, address, extra_info, avatar_url, avatar_path, avatar_original_path,
			avatar_crop_x, avatar_crop_y, avatar_crop_scale, avatar_crop_size,
			is_verified, verified_at, updated_at,
			COALESCE(telegram_chat_id,0), COALESCE(notify_tasks_telegram,TRUE)
		FROM users WHERE email=$1 AND COALESCE(is_active, TRUE) = TRUE
	`
	u, d := &models.User{}, &userDBFields{}
	if err := r.DB.QueryRow(q, email).Scan(d.dest(u)...); err != nil {
		return nil, err
	}
	d.apply(u)
	return u, nil
}

func (r *userRepository) GetAuthByEmail(email string) (*models.User, error) {
	const q = `
		SELECT
			id,
			COALESCE(company_name, ''),
			COALESCE(bin_iin, ''),
			COALESCE(first_name, ''),
			COALESCE(last_name, ''),
			COALESCE(middle_name, ''),
			COALESCE(position, ''),
			email,
			password_hash,
			role_id,
			branch_id,
			COALESCE(is_active, TRUE),
			refresh_token,
			refresh_expires_at,
			COALESCE(refresh_revoked, FALSE),
			COALESCE(phone, ''),
			COALESCE(is_verified, FALSE),
			verified_at,
			COALESCE(telegram_chat_id,0),
			COALESCE(notify_tasks_telegram,TRUE)
		FROM users
		WHERE email=$1
		  AND COALESCE(is_active, TRUE) = TRUE
	`
	u, d := &models.User{}, &userAuthDBFields{}
	if err := r.DB.QueryRow(q, email).Scan(d.dest(u)...); err != nil {
		return nil, err
	}
	d.apply(u)
	return u, nil
}

func (r *userRepository) GetCount() (int, error) {
	var c int
	err := r.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE COALESCE(is_active, TRUE) = TRUE`).Scan(&c)
	return c, err
}

func (r *userRepository) GetCountByRole(roleID int) (int, error) {
	var c int
	err := r.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE role_id=$1 AND COALESCE(is_active, TRUE) = TRUE`, roleID).Scan(&c)
	return c, err
}

func (r *userRepository) UpdateProfile(userID int, profile *models.User) error {
	const q = `
		UPDATE users SET
			bin_iin=$1,
			first_name=$2,
			last_name=$3,
			middle_name=$4,
			phone=$5,
			address=$6,
			extra_info=$7,
			updated_at=NOW()
		WHERE id=$8
	`
	_, err := r.DB.Exec(q,
		nullableString(profile.BinIin),
		nullableString(profile.FirstName),
		nullableString(profile.LastName),
		nullableString(profile.MiddleName),
		nullableString(profile.Phone),
		nullableString(profile.Address),
		nullableString(profile.ExtraInfo),
		userID,
	)
	return err
}

func (r *userRepository) UpdateAvatar(userID int, avatarURL, avatarPath, originalPath string) error {
	_, err := r.DB.Exec(`
		UPDATE users SET
			avatar_url=$1,
			avatar_path=$2,
			avatar_original_path=$3,
			avatar_crop_x=NULL,
			avatar_crop_y=NULL,
			avatar_crop_scale=NULL,
			avatar_crop_size=NULL,
			updated_at=NOW()
		WHERE id=$4
	`, nullableString(avatarURL), nullableString(avatarPath), nullableString(originalPath), userID)
	return err
}

func (r *userRepository) UpdateAvatarCrop(userID int, cropX, cropY, cropScale, cropSize *float64) error {
	_, err := r.DB.Exec(`
		UPDATE users SET
			avatar_crop_x=$1,
			avatar_crop_y=$2,
			avatar_crop_scale=$3,
			avatar_crop_size=$4,
			updated_at=NOW()
		WHERE id=$5
	`, cropX, cropY, cropScale, cropSize, userID)
	return err
}

func (r *userRepository) DeleteAvatar(userID int) error {
	_, err := r.DB.Exec(`
		UPDATE users SET
			avatar_url=NULL,
			avatar_path=NULL,
			avatar_original_path=NULL,
			avatar_crop_x=NULL,
			avatar_crop_y=NULL,
			avatar_crop_scale=NULL,
			avatar_crop_size=NULL,
			updated_at=NOW()
		WHERE id=$1
	`, userID)
	return err
}

// refreshGrace — сколько уже обменянный refresh-токен ещё принимается. Две
// вкладки одного браузера продлевают сессию в одну и ту же секунду одним и тем
// же токеном; без запаса вторая получала 401 и выкидывала сотрудника на экран
// входа во всех вкладках (жалоба визового отдела 08.12.2026).
const refreshGrace = `INTERVAL '2 minutes'`

// UpdateRefresh заводит новую сессию входа. Сессии других устройств остаются:
// вход с телефона больше не выкидывает сотрудника на компьютере.
func (r *userRepository) UpdateRefresh(userID int, token string, expiresAt time.Time) error {
	stored := hashRefreshToken(token)
	if stored == "" {
		return errors.New("empty refresh token")
	}
	tx, err := r.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := cleanupRefreshTx(tx, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO user_refresh_tokens (user_id, token_hash, expires_at) VALUES ($1, $2, $3)`, userID, stored, expiresAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE users SET refresh_revoked=FALSE WHERE id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// cleanupRefreshTx убирает протухшие, отозванные и давно обменянные сессии.
func cleanupRefreshTx(tx *sql.Tx, userID int) error {
	_, err := tx.Exec(`
		DELETE FROM user_refresh_tokens
		WHERE user_id=$1
		  AND (expires_at < NOW() OR revoked OR rotated_at < NOW() - INTERVAL '1 day')
	`, userID)
	return err
}

func (r *userRepository) RotateRefresh(oldToken, newToken string, newExpiresAt time.Time) (*models.User, error) {
	newStored := hashRefreshToken(newToken)
	oldHashed := hashRefreshToken(oldToken)
	if newStored == "" || oldHashed == "" {
		return nil, sql.ErrNoRows
	}
	tx, err := r.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var userID int
	err = tx.QueryRow(`
		UPDATE user_refresh_tokens
		SET rotated_at = COALESCE(rotated_at, NOW())
		WHERE token_hash=$1
		  AND NOT revoked
		  AND expires_at > NOW()
		  AND (rotated_at IS NULL OR rotated_at > NOW() - `+refreshGrace+`)
		RETURNING user_id
	`, oldHashed).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		// Токен, выданный до 08.12.2026, лежит в users. Переносим его в
		// user_refresh_tokens уже обменянным, чтобы соседняя вкладка с тем же
		// токеном тоже прошла в пределах запаса.
		var exp time.Time
		err = tx.QueryRow(`
			UPDATE users
			SET refresh_token=NULL
			WHERE (refresh_token=$1 OR refresh_token=$2)
			  AND COALESCE(is_active, TRUE) = TRUE
			  AND refresh_revoked = FALSE
			  AND refresh_expires_at > NOW()
			RETURNING id, refresh_expires_at
		`, strings.TrimSpace(oldToken), oldHashed).Scan(&userID, &exp)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`
			INSERT INTO user_refresh_tokens (user_id, token_hash, expires_at, rotated_at)
			VALUES ($1, $2, $3, NOW())
			ON CONFLICT (token_hash) DO NOTHING
		`, userID, oldHashed, exp); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}

	if err := cleanupRefreshTx(tx, userID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO user_refresh_tokens (user_id, token_hash, expires_at) VALUES ($1, $2, $3)`, userID, newStored, newExpiresAt); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	u, err := r.GetByID(userID)
	if err != nil {
		return nil, err
	}
	u.RefreshToken = nil
	exp := newExpiresAt
	u.RefreshExpiresAt = &exp
	u.RefreshRevoked = false
	return u, nil
}

// ClearRefresh гасит все сессии сотрудника на всех устройствах.
func (r *userRepository) ClearRefresh(userID int) error {
	if _, err := r.DB.Exec(`UPDATE user_refresh_tokens SET revoked=TRUE WHERE user_id=$1`, userID); err != nil {
		return err
	}
	_, err := r.DB.Exec(`UPDATE users SET refresh_token=NULL, refresh_expires_at=NULL, refresh_revoked=TRUE WHERE id=$1`, userID)
	return err
}

func (r *userRepository) GetByRefreshToken(token string) (*models.User, error) {
	hashed := hashRefreshToken(token)
	if hashed == "" {
		return nil, sql.ErrNoRows
	}
	var (
		userID int
		exp    time.Time
	)
	err := r.DB.QueryRow(`
		SELECT t.user_id, t.expires_at
		FROM user_refresh_tokens t
		WHERE t.token_hash=$1
		  AND NOT t.revoked
		  AND (t.rotated_at IS NULL OR t.rotated_at > NOW() - `+refreshGrace+`)
	`, hashed).Scan(&userID, &exp)
	if err == nil {
		u, err := r.GetByID(userID)
		if err != nil {
			return nil, err
		}
		if !u.IsActive {
			return nil, sql.ErrNoRows
		}
		u.RefreshToken = nil
		u.RefreshExpiresAt = &exp
		u.RefreshRevoked = false
		return u, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return r.getByLegacyRefreshToken(token)
}

// getByLegacyRefreshToken — токены, выданные до 08.12.2026 (один на сотрудника,
// в users). Через 30 дней после выкладки их не останется.
func (r *userRepository) getByLegacyRefreshToken(token string) (*models.User, error) {
	normalized := strings.TrimSpace(token)
	hashed := hashRefreshToken(token)
	const q = `
		SELECT
			id, company_name, bin_iin, first_name, last_name, middle_name, position,
			email, password_hash, role_id, branch_id, department_id, is_active,
			refresh_token, refresh_expires_at, refresh_revoked,
			phone, internal_phone, address, extra_info, avatar_url, avatar_path, avatar_original_path,
			avatar_crop_x, avatar_crop_y, avatar_crop_scale, avatar_crop_size,
			is_verified, verified_at, updated_at,
			COALESCE(telegram_chat_id,0), COALESCE(notify_tasks_telegram,TRUE)
		FROM users
		WHERE (refresh_token=$1 OR refresh_token=$2)
		  AND COALESCE(is_active, TRUE) = TRUE
	`
	u, d := &models.User{}, &userDBFields{}
	if err := r.DB.QueryRow(q, normalized, hashed).Scan(d.dest(u)...); err != nil {
		return nil, err
	}
	d.apply(u)
	if u.RefreshToken != nil && isHashedRefreshToken(*u.RefreshToken) {
		u.RefreshToken = nil
	}
	return u, nil
}

func (r *userRepository) VerifyUser(userID int) error {
	_, err := r.DB.Exec(`UPDATE users SET is_verified=TRUE, verified_at=NOW() WHERE id=$1`, userID)
	return err
}

func (r *userRepository) UpdateTelegramLink(userID int, chatID int64, enable bool) error {
	if chatID == 0 {
		_, err := r.DB.Exec(`UPDATE users SET telegram_chat_id=NULL, notify_tasks_telegram=FALSE WHERE id=$1`, userID)
		return err
	}
	tx, err := r.DB.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE users SET telegram_chat_id=NULL, notify_tasks_telegram=FALSE WHERE telegram_chat_id=$1 AND id<>$2`, chatID, userID); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err = tx.Exec(`UPDATE users SET telegram_chat_id=$1, notify_tasks_telegram=$2 WHERE id=$3`, chatID, enable, userID); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (r *userRepository) GetByIDSimple(id int) (*models.User, error) {
	row := r.DB.QueryRow(`SELECT id, email, COALESCE(telegram_chat_id,0), COALESCE(notify_tasks_telegram,TRUE) FROM users WHERE id=$1`, id)
	var u models.User
	var tgChatID sql.NullInt64
	var tgNotify sql.NullBool
	if err := row.Scan(&u.ID, &u.Email, &tgChatID, &tgNotify); err != nil {
		return nil, err
	}
	if tgChatID.Valid {
		u.TelegramChatID = tgChatID.Int64
	}
	if tgNotify.Valid {
		u.NotifyTasksTelegram = tgNotify.Bool
	}
	return &u, nil
}

// GetAccountStatus — лёгкая выборка состояния учётки (по PK) для проверки
// доступа на каждом запросе: заблокированный (is_active=FALSE) или
// неподтверждённый (is_verified=FALSE) сотрудник не должен работать в системе
// даже с ещё живым access/refresh-токеном.
// GetAccountState — GetAccountStatus плюс текущая роль: права считаются по
// роли из БД, а не по роли, зашитой в токен при входе.
func (r *userRepository) GetAccountState(id int) (bool, bool, int, error) {
	var isActive, isVerified bool
	var roleID int
	err := r.DB.QueryRow(`
		SELECT COALESCE(is_active, TRUE), COALESCE(is_verified, FALSE), COALESCE(role_id, 0)
		FROM users
		WHERE id = $1`, id).Scan(&isActive, &isVerified, &roleID)
	if err != nil {
		return false, false, 0, err
	}
	return isActive, isVerified, roleID, nil
}

func (r *userRepository) GetAccountStatus(id int) (bool, bool, error) {
	var isActive, isVerified bool
	err := r.DB.QueryRow(`
		SELECT COALESCE(is_active, TRUE), COALESCE(is_verified, FALSE)
		FROM users
		WHERE id = $1`, id).Scan(&isActive, &isVerified)
	if err != nil {
		return false, false, err
	}
	return isActive, isVerified, nil
}

func (r *userRepository) GetTelegramSettings(ctx context.Context, userID int64) (int64, bool, error) {
	var chat sql.NullInt64
	var notify bool
	err := r.DB.QueryRowContext(ctx, `
		SELECT telegram_chat_id,
		       CASE WHEN COALESCE(is_active, TRUE) THEN notify_tasks_telegram ELSE FALSE END
		FROM users
		WHERE id=$1
	`, userID).Scan(&chat, &notify)
	if err != nil {
		return 0, false, err
	}
	if chat.Valid {
		return chat.Int64, notify, nil
	}
	return 0, notify, nil
}

func (r *userRepository) GetByChatID(ctx context.Context, chatID int64) (*models.User, error) {
	const q = `
		SELECT
			id, company_name, bin_iin, first_name, last_name, middle_name, position,
			email, password_hash, role_id, branch_id, department_id, is_active,
			refresh_token, refresh_expires_at, refresh_revoked,
			phone, internal_phone, address, extra_info, avatar_url, avatar_path, avatar_original_path,
			avatar_crop_x, avatar_crop_y, avatar_crop_scale, avatar_crop_size,
			is_verified, verified_at, updated_at,
			COALESCE(telegram_chat_id,0), COALESCE(notify_tasks_telegram,TRUE)
		FROM users
		WHERE telegram_chat_id=$1
		  AND COALESCE(is_active, TRUE) = TRUE
		LIMIT 1
	`
	u, d := &models.User{}, &userDBFields{}
	if err := r.DB.QueryRowContext(ctx, q, chatID).Scan(d.dest(u)...); err != nil {
		return nil, err
	}
	d.apply(u)
	return u, nil
}

func (r *userRepository) GetDepartmentIDByCode(code string) (*int, error) {
	var id int
	err := r.DB.QueryRow(`SELECT id FROM departments WHERE code = $1 AND is_active = TRUE LIMIT 1`, code).Scan(&id)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

type userDBFields struct {
	companyName, binIin                       sql.NullString
	firstName, lastName, middleName, position sql.NullString
	address, extraInfo                        sql.NullString
	avatarURL, avatarPath, avatarOriginalPath sql.NullString
	roleID, branchID, departmentID            sql.NullInt64
	isActive, rr, isVerified, tgNotify        sql.NullBool
	rt, phone, internalPhone                  sql.NullString
	avatarCropX, avatarCropY                  sql.NullFloat64
	avatarCropScale, avatarCropSize           sql.NullFloat64
	rte, verifiedAt, updatedAt                sql.NullTime
	tgChatID                                  sql.NullInt64
}

func (d *userDBFields) dest(u *models.User) []interface{} {
	return []interface{}{
		&u.ID, &d.companyName, &d.binIin, &d.firstName, &d.lastName, &d.middleName, &d.position,
		&u.Email, &u.PasswordHash, &d.roleID, &d.branchID, &d.departmentID, &d.isActive,
		&d.rt, &d.rte, &d.rr,
		&d.phone, &d.internalPhone, &d.address, &d.extraInfo, &d.avatarURL, &d.avatarPath, &d.avatarOriginalPath,
		&d.avatarCropX, &d.avatarCropY, &d.avatarCropScale, &d.avatarCropSize,
		&d.isVerified, &d.verifiedAt, &d.updatedAt,
		&d.tgChatID, &d.tgNotify,
	}
}

func (d *userDBFields) apply(u *models.User) {
	if d.companyName.Valid {
		u.CompanyName = d.companyName.String
	}
	if d.binIin.Valid {
		u.BinIin = d.binIin.String
	}
	if d.firstName.Valid {
		u.FirstName = d.firstName.String
	}
	if d.lastName.Valid {
		u.LastName = d.lastName.String
	}
	if d.middleName.Valid {
		u.MiddleName = d.middleName.String
	}
	if d.position.Valid {
		u.Position = d.position.String
	}
	if d.roleID.Valid {
		u.RoleID = int(d.roleID.Int64)
	}
	if d.branchID.Valid {
		bid := int(d.branchID.Int64)
		u.BranchID = &bid
	}
	if d.departmentID.Valid {
		did := int(d.departmentID.Int64)
		u.DepartmentID = &did
	}
	if d.isActive.Valid {
		u.IsActive = d.isActive.Bool
	}
	if d.rt.Valid {
		v := d.rt.String
		u.RefreshToken = &v
	}
	if d.rte.Valid {
		v := d.rte.Time
		u.RefreshExpiresAt = &v
	}
	if d.rr.Valid {
		u.RefreshRevoked = d.rr.Bool
	}
	if d.phone.Valid {
		u.Phone = d.phone.String
	}
	if d.internalPhone.Valid {
		u.InternalPhone = d.internalPhone.String
	}
	if d.address.Valid {
		u.Address = d.address.String
	}
	if d.extraInfo.Valid {
		u.ExtraInfo = d.extraInfo.String
	}
	if d.avatarURL.Valid {
		u.AvatarURL = d.avatarURL.String
	}
	if d.avatarPath.Valid {
		u.AvatarPath = d.avatarPath.String
	}
	if d.avatarOriginalPath.Valid {
		u.AvatarOriginalPath = d.avatarOriginalPath.String
	}
	if d.avatarCropX.Valid {
		v := d.avatarCropX.Float64
		u.AvatarCropX = &v
	}
	if d.avatarCropY.Valid {
		v := d.avatarCropY.Float64
		u.AvatarCropY = &v
	}
	if d.avatarCropScale.Valid {
		v := d.avatarCropScale.Float64
		u.AvatarCropScale = &v
	}
	if d.avatarCropSize.Valid {
		v := d.avatarCropSize.Float64
		u.AvatarCropSize = &v
	}
	if d.isVerified.Valid {
		u.IsVerified = d.isVerified.Bool
	}
	if d.verifiedAt.Valid {
		v := d.verifiedAt.Time
		u.VerifiedAt = &v
	}
	if d.updatedAt.Valid {
		v := d.updatedAt.Time
		u.UpdatedAt = &v
	}
	if d.tgChatID.Valid {
		u.TelegramChatID = d.tgChatID.Int64
	}
	u.IIN = u.BinIin
	if d.tgNotify.Valid {
		u.NotifyTasksTelegram = d.tgNotify.Bool
	}
}

type userAuthDBFields struct {
	companyName, binIin                       sql.NullString
	firstName, lastName, middleName, position sql.NullString
	roleID, branchID                          sql.NullInt64
	isActive, rr, isVerified, tgNotify        sql.NullBool
	rt, phone                                 sql.NullString
	rte, verifiedAt                           sql.NullTime
	tgChatID                                  sql.NullInt64
}

func (d *userAuthDBFields) dest(u *models.User) []interface{} {
	return []interface{}{
		&u.ID, &d.companyName, &d.binIin, &d.firstName, &d.lastName, &d.middleName, &d.position,
		&u.Email, &u.PasswordHash, &d.roleID, &d.branchID, &d.isActive,
		&d.rt, &d.rte, &d.rr,
		&d.phone, &d.isVerified, &d.verifiedAt,
		&d.tgChatID, &d.tgNotify,
	}
}

func (d *userAuthDBFields) apply(u *models.User) {
	if d.companyName.Valid {
		u.CompanyName = d.companyName.String
	}
	if d.binIin.Valid {
		u.BinIin = d.binIin.String
	}
	if d.firstName.Valid {
		u.FirstName = d.firstName.String
	}
	if d.lastName.Valid {
		u.LastName = d.lastName.String
	}
	if d.middleName.Valid {
		u.MiddleName = d.middleName.String
	}
	if d.position.Valid {
		u.Position = d.position.String
	}
	if d.roleID.Valid {
		u.RoleID = int(d.roleID.Int64)
	}
	if d.branchID.Valid {
		bid := int(d.branchID.Int64)
		u.BranchID = &bid
	}
	if d.isActive.Valid {
		u.IsActive = d.isActive.Bool
	}
	if d.rt.Valid {
		v := d.rt.String
		u.RefreshToken = &v
	}
	if d.rte.Valid {
		v := d.rte.Time
		u.RefreshExpiresAt = &v
	}
	if d.rr.Valid {
		u.RefreshRevoked = d.rr.Bool
	}
	if d.phone.Valid {
		u.Phone = d.phone.String
	}
	if d.isVerified.Valid {
		u.IsVerified = d.isVerified.Bool
	}
	if d.verifiedAt.Valid {
		v := d.verifiedAt.Time
		u.VerifiedAt = &v
	}
	if d.tgChatID.Valid {
		u.TelegramChatID = d.tgChatID.Int64
	}
	u.IIN = u.BinIin
	if d.tgNotify.Valid {
		u.NotifyTasksTelegram = d.tgNotify.Bool
	}
}

func nullableString(v string) interface{} {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return strings.TrimSpace(v)
}
