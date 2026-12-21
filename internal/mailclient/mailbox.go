package mailclient

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
)

// Роли папок — по ним интерфейс показывает «Входящие», «Отправленные» и т.д.
const (
	RoleInbox   = "inbox"
	RoleSent    = "sent"
	RoleDrafts  = "drafts"
	RoleTrash   = "trash"
	RoleJunk    = "junk"
	RoleArchive = "archive"
)

// Folder — папка ящика.
type Folder struct {
	Path     string
	Name     string
	Delim    string
	Role     string
	NoSelect bool
}

// FolderStatus — счётчики папки.
type FolderStatus struct {
	Total       uint32
	Unread      uint32
	UIDNext     uint32
	UIDValidity uint32
}

// Address — адрес отправителя или получателя.
type Address struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

// Header — заголовок письма для списка (без текста).
type Header struct {
	UID            uint32
	MessageID      string
	InReplyTo      string
	Subject        string
	From           Address
	To             []Address
	Cc             []Address
	Date           time.Time
	Size           int64
	Seen           bool
	Flagged        bool
	Answered       bool
	Important      bool
	HasAttachments bool
}

// Flags — флаги письма. Flagged — «Избранное» (звёздочка, \Flagged),
// Important — «Важное» (ключевое слово $Important, 21.12.2026).
type Flags struct {
	Seen, Flagged, Answered, Important bool
}

var roleNames = map[string]string{
	"sent": RoleSent, "sent items": RoleSent, "sent messages": RoleSent, "отправленные": RoleSent,
	"drafts": RoleDrafts, "draft": RoleDrafts, "черновики": RoleDrafts,
	"trash": RoleTrash, "deleted": RoleTrash, "deleted items": RoleTrash, "deleted messages": RoleTrash, "корзина": RoleTrash, "удаленные": RoleTrash, "удалённые": RoleTrash,
	"junk": RoleJunk, "spam": RoleJunk, "спам": RoleJunk,
	"archive": RoleArchive, "архив": RoleArchive,
}

func folderRole(path, name string, attrs []imap.MailboxAttr) string {
	if strings.EqualFold(path, "INBOX") {
		return RoleInbox
	}
	for _, a := range attrs {
		switch a {
		case imap.MailboxAttrSent:
			return RoleSent
		case imap.MailboxAttrDrafts:
			return RoleDrafts
		case imap.MailboxAttrTrash:
			return RoleTrash
		case imap.MailboxAttrJunk:
			return RoleJunk
		case imap.MailboxAttrArchive:
			return RoleArchive
		}
	}
	return roleNames[strings.ToLower(strings.TrimSpace(name))]
}

// Folders — все папки ящика.
func (s *Session) Folders() ([]Folder, error) {
	list, err := s.c.List("", "*", nil).Collect()
	if err != nil {
		return nil, fmt.Errorf("list folders: %w", err)
	}
	out := make([]Folder, 0, len(list))
	seenRole := map[string]bool{}
	for _, l := range list {
		f := Folder{Path: l.Mailbox, Name: l.Mailbox}
		if l.Delim != 0 {
			f.Delim = string(l.Delim)
			if i := strings.LastIndex(l.Mailbox, f.Delim); i >= 0 && i < len(l.Mailbox)-1 {
				f.Name = l.Mailbox[i+1:]
			}
		}
		for _, a := range l.Attrs {
			if a == imap.MailboxAttrNoSelect || a == imap.MailboxAttrNonExistent {
				f.NoSelect = true
			}
		}
		f.Role = folderRole(l.Mailbox, f.Name, l.Attrs)
		// Одна папка на роль: вторая «Sent» остаётся обычной папкой.
		if f.Role != "" {
			if seenRole[f.Role] {
				f.Role = ""
			} else {
				seenRole[f.Role] = true
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// Status — счётчики папки без её открытия.
func (s *Session) Status(path string) (*FolderStatus, error) {
	d, err := s.c.Status(path, &imap.StatusOptions{NumMessages: true, NumUnseen: true, UIDNext: true, UIDValidity: true}).Wait()
	if err != nil {
		return nil, fmt.Errorf("status %q: %w", path, err)
	}
	st := &FolderStatus{UIDNext: uint32(d.UIDNext), UIDValidity: d.UIDValidity}
	if d.NumMessages != nil {
		st.Total = *d.NumMessages
	}
	if d.NumUnseen != nil {
		st.Unread = *d.NumUnseen
	}
	return st, nil
}

// Open открывает папку только для чтения и возвращает её счётчики.
func (s *Session) OpenFolder(path string) (*FolderStatus, error) {
	d, err := s.selectFolder(path, true)
	if err != nil {
		return nil, err
	}
	return &FolderStatus{Total: d.NumMessages, UIDNext: uint32(d.UIDNext), UIDValidity: d.UIDValidity}, nil
}

var headerFetch = &imap.FetchOptions{
	UID: true, Flags: true, Envelope: true, RFC822Size: true, InternalDate: true,
	BodyStructure: &imap.FetchItemBodyStructure{Extended: true},
}

// FetchNewest — последние limit писем открытой папки (total — число писем в ней).
func (s *Session) FetchNewest(total uint32, limit int) ([]Header, error) {
	if total == 0 || limit <= 0 {
		return nil, nil
	}
	start := uint32(1)
	if total > uint32(limit) {
		start = total - uint32(limit) + 1
	}
	var set imap.SeqSet
	set.AddRange(start, total)
	return s.fetchHeaders(set)
}

// FetchUIDs — письма открытой папки с UID от from до to включительно
// (to = 0 — до последнего).
func (s *Session) FetchUIDs(from, to uint32) ([]Header, error) {
	if from == 0 {
		from = 1
	}
	var set imap.UIDSet
	set.AddRange(imap.UID(from), imap.UID(to))
	hs, err := s.fetchHeaders(set)
	if err != nil {
		return nil, err
	}
	// «N:*» сервер отдаёт хотя бы одно (последнее) письмо, даже если его UID меньше N.
	out := hs[:0]
	for _, h := range hs {
		if h.UID >= from && (to == 0 || h.UID <= to) {
			out = append(out, h)
		}
	}
	return out, nil
}

func (s *Session) fetchHeaders(set imap.NumSet) ([]Header, error) {
	msgs, err := s.c.Fetch(set, headerFetch).Collect()
	if err != nil {
		return nil, fmt.Errorf("fetch headers: %w", err)
	}
	out := make([]Header, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, headerFrom(m.UID, m.Flags, m.Envelope, m.InternalDate, m.RFC822Size, m.BodyStructure))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out, nil
}

func headerFrom(uid imap.UID, flags []imap.Flag, env *imap.Envelope, internal time.Time, size int64, bs imap.BodyStructure) Header {
	h := Header{UID: uint32(uid), Size: size, Date: internal}
	fl := flagsOf(flags)
	h.Seen, h.Flagged, h.Answered, h.Important = fl.Seen, fl.Flagged, fl.Answered, fl.Important
	if env != nil {
		h.Subject = env.Subject
		h.MessageID = env.MessageID
		if len(env.InReplyTo) > 0 {
			h.InReplyTo = env.InReplyTo[0]
		}
		if !env.Date.IsZero() {
			h.Date = env.Date
		}
		if len(env.From) > 0 {
			h.From = addrOf(env.From[0])
		}
		h.To = addrsOf(env.To)
		h.Cc = addrsOf(env.Cc)
	}
	h.HasAttachments = hasAttachments(bs)
	return h
}

func addrOf(a imap.Address) Address { return Address{Name: a.Name, Email: a.Addr()} }

func addrsOf(list []imap.Address) []Address {
	out := make([]Address, 0, len(list))
	for _, a := range list {
		if a.Addr() == "" {
			continue
		}
		out = append(out, addrOf(a))
	}
	return out
}

func flagsOf(flags []imap.Flag) Flags {
	var f Flags
	for _, fl := range flags {
		switch fl {
		case imap.FlagSeen:
			f.Seen = true
		case imap.FlagFlagged:
			f.Flagged = true
		case imap.FlagAnswered:
			f.Answered = true
		default:
			if strings.EqualFold(string(fl), string(FlagImportant)) {
				f.Important = true
			}
		}
	}
	return f
}

func hasAttachments(bs imap.BodyStructure) bool {
	if bs == nil {
		return false
	}
	found := false
	bs.Walk(func(path []int, part imap.BodyStructure) bool {
		sp, ok := part.(*imap.BodyStructureSinglePart)
		if !ok {
			return true
		}
		if d := sp.Disposition(); d != nil && strings.EqualFold(d.Value, "attachment") {
			found = true
		} else if sp.Filename() != "" && !strings.HasPrefix(sp.MediaType(), "text/") && sp.ID == "" {
			found = true
		}
		return !found
	})
	return found
}

// FetchFlags — флаги писем открытой папки в диапазоне UID; кого нет в ответе —
// удалены на сервере.
func (s *Session) FetchFlags(from, to uint32) (map[uint32]Flags, error) {
	if from == 0 {
		from = 1
	}
	var set imap.UIDSet
	set.AddRange(imap.UID(from), imap.UID(to))
	msgs, err := s.c.Fetch(set, &imap.FetchOptions{UID: true, Flags: true}).Collect()
	if err != nil {
		return nil, fmt.Errorf("fetch flags: %w", err)
	}
	out := make(map[uint32]Flags, len(msgs))
	for _, m := range msgs {
		out[uint32(m.UID)] = flagsOf(m.Flags)
	}
	return out, nil
}

// FetchRaw — письмо целиком (без пометки «прочитано»).
func (s *Session) FetchRaw(path string, uid uint32) ([]byte, error) {
	if s.selected != path {
		if _, err := s.selectFolder(path, true); err != nil {
			return nil, err
		}
	}
	section := &imap.FetchItemBodySection{Peek: true}
	msgs, err := s.c.Fetch(imap.UIDSetNum(imap.UID(uid)), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{section}}).Collect()
	if err != nil {
		return nil, fmt.Errorf("fetch message: %w", err)
	}
	for _, m := range msgs {
		if uint32(m.UID) == uid {
			return m.FindBodySection(section), nil
		}
	}
	return nil, ErrNotFound
}

// ErrNotFound — письма нет на сервере (удалили в другой программе).
var ErrNotFound = fmt.Errorf("mail: message not found")

// SetFlag ставит или снимает флаг письма.
func (s *Session) SetFlag(path string, uid uint32, flag imap.Flag, on bool) error {
	return s.SetFlagMany(path, []uint32{uid}, flag, on)
}

// SetFlagMany — флаг сразу у нескольких писем папки (одна команда STORE).
func (s *Session) SetFlagMany(path string, uids []uint32, flag imap.Flag, on bool) error {
	if len(uids) == 0 {
		return nil
	}
	if err := s.ensureWritable(path); err != nil {
		return err
	}
	op := imap.StoreFlagsAdd
	if !on {
		op = imap.StoreFlagsDel
	}
	return s.c.Store(uidSet(uids), &imap.StoreFlags{Op: op, Silent: true, Flags: []imap.Flag{flag}}, nil).Close()
}

func uidSet(uids []uint32) imap.UIDSet {
	var set imap.UIDSet
	for _, u := range uids {
		set.AddNum(imap.UID(u))
	}
	return set
}

// Seen / Flagged / Answered / Important — флаги для SetFlag.
var (
	FlagSeen      = imap.FlagSeen
	FlagFlagged   = imap.FlagFlagged
	FlagAnswered  = imap.FlagAnswered
	FlagImportant = imap.Flag("$Important")
)

// Move переносит письмо в другую папку.
func (s *Session) Move(path string, uid uint32, dest string) error {
	return s.MoveMany(path, []uint32{uid}, dest)
}

// MoveMany переносит несколько писем папки.
func (s *Session) MoveMany(path string, uids []uint32, dest string) error {
	if len(uids) == 0 {
		return nil
	}
	if err := s.ensureWritable(path); err != nil {
		return err
	}
	set := uidSet(uids)
	if s.hasCap(imap.CapMove) {
		if _, err := s.c.Move(set, dest).Wait(); err != nil {
			return fmt.Errorf("move: %w", err)
		}
		return nil
	}
	if _, err := s.c.Copy(set, dest).Wait(); err != nil {
		return fmt.Errorf("copy: %w", err)
	}
	return s.expungeSet(set)
}

// MoveAll переносит все письма папки (перед её удалением).
func (s *Session) MoveAll(path, dest string) error {
	if err := s.ensureWritable(path); err != nil {
		return err
	}
	var set imap.SeqSet
	set.AddRange(1, 0) // 1:*
	if s.hasCap(imap.CapMove) {
		if _, err := s.c.Move(set, dest).Wait(); err != nil {
			return fmt.Errorf("move all: %w", err)
		}
		return nil
	}
	if _, err := s.c.Copy(set, dest).Wait(); err != nil {
		return fmt.Errorf("copy all: %w", err)
	}
	if err := s.c.Store(set, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err != nil {
		return err
	}
	return s.c.Expunge().Close()
}

// Delete удаляет письмо из папки окончательно.
func (s *Session) Delete(path string, uid uint32) error {
	return s.DeleteMany(path, []uint32{uid})
}

// DeleteMany — окончательно удалить несколько писем папки.
func (s *Session) DeleteMany(path string, uids []uint32) error {
	if len(uids) == 0 {
		return nil
	}
	if err := s.ensureWritable(path); err != nil {
		return err
	}
	return s.expungeSet(uidSet(uids))
}

func (s *Session) expunge(uid uint32) error {
	return s.expungeSet(imap.UIDSetNum(imap.UID(uid)))
}

func (s *Session) expungeSet(set imap.UIDSet) error {
	if err := s.c.Store(set, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err != nil {
		return fmt.Errorf("mark deleted: %w", err)
	}
	if s.hasCap(imap.CapUIDPlus) {
		return s.c.UIDExpunge(set).Close()
	}
	return s.c.Expunge().Close()
}

// Append кладёт письмо в папку (копия отправленного — в «Отправленные»).
func (s *Session) Append(path string, raw []byte, seen bool) error {
	var flags []imap.Flag
	if seen {
		flags = append(flags, imap.FlagSeen)
	}
	cmd := s.c.Append(path, int64(len(raw)), &imap.AppendOptions{Flags: flags, Time: time.Now()})
	if _, err := cmd.Write(raw); err != nil {
		return fmt.Errorf("append write: %w", err)
	}
	if err := cmd.Close(); err != nil {
		return fmt.Errorf("append close: %w", err)
	}
	if _, err := cmd.Wait(); err != nil {
		return fmt.Errorf("append: %w", err)
	}
	return nil
}

// CreateFolder создаёт папку (например, «Sent», если её нет).
func (s *Session) CreateFolder(path string) error {
	return s.c.Create(path, nil).Wait()
}

// RenameFolder переименовывает папку.
func (s *Session) RenameFolder(path, newPath string) error {
	if s.selected == path {
		_ = s.c.Unselect().Wait()
		s.selected = ""
	}
	return s.c.Rename(path, newPath, nil).Wait()
}

// DeleteFolder удаляет папку вместе с письмами.
func (s *Session) DeleteFolder(path string) error {
	if s.selected == path {
		_ = s.c.Unselect().Wait()
		s.selected = ""
	}
	return s.c.Delete(path).Wait()
}

