// Package mocksmtp provides a mock SMTP server for testing.
package mocksmtp

import (
	"io"
	"slices"
	"sync"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
)

// ReceivedValues contains all the data received from the SMTP server. Reads and
// writes are synchronized; use Snapshot to read a consistent copy.
type ReceivedValues struct {
	mu        sync.Mutex
	usernames []string
	passwords []string
	froms     []string
	rcpts     []string
	datas     [][]byte
}

// Snapshot is a consistent copy of the received values.
type Snapshot struct {
	Usernames []string
	Passwords []string
	Froms     []string
	Rcpts     []string
	Datas     [][]byte
}

// Snapshot returns a copy of the received values.
func (v *ReceivedValues) Snapshot() Snapshot {
	v.mu.Lock()
	defer v.mu.Unlock()
	return Snapshot{
		Usernames: slices.Clone(v.usernames),
		Passwords: slices.Clone(v.passwords),
		Froms:     slices.Clone(v.froms),
		Rcpts:     slices.Clone(v.rcpts),
		Datas:     slices.Clone(v.datas),
	}
}

func (v *ReceivedValues) addAuth(username, password string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.usernames = append(v.usernames, username)
	v.passwords = append(v.passwords, password)
}

func (v *ReceivedValues) addFrom(from string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.froms = append(v.froms, from)
}

func (v *ReceivedValues) addRcpt(to string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.rcpts = append(v.rcpts, to)
}

func (v *ReceivedValues) addData(b []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.datas = append(v.datas, b)
}

type backend struct {
	values *ReceivedValues
}

var _ smtp.Backend = (*backend)(nil)

func (b *backend) NewSession(_ *smtp.Conn) (smtp.Session, error) {
	return &session{
		values: b.values,
	}, nil
}

type session struct {
	values *ReceivedValues
}

var _ smtp.Session = (*session)(nil)
var _ smtp.AuthSession = (*session)(nil)

func (s *session) AuthMechanisms() []string {
	return []string{sasl.Plain}
}

func (s *session) Auth(_ string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(_, username, password string) error {
		s.values.addAuth(username, password)
		return nil
	}), nil
}

func (s *session) Mail(from string, _ *smtp.MailOptions) error {
	s.values.addFrom(from)
	return nil
}

func (s *session) Rcpt(to string, _ *smtp.RcptOptions) error {
	s.values.addRcpt(to)
	return nil
}

func (s *session) Data(r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.values.addData(b)
	return nil
}

func (*session) Reset() {}

func (*session) Logout() error {
	return nil
}
