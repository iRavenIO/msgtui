package telegram

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// Login links the account: show is given the code's link (to draw as a QR
// code, scanned in Telegram: Settings > Devices > Link Desktop Device),
// again when it expires; password is asked when the account has two-step
// verification. It returns the account's name.
func (c *Connector) Login(ctx context.Context, show func(url string), password func() (string, error)) (string, error) {
	if c.app.ID == 0 || c.app.Hash == "" {
		return "", errors.New("this build has no Telegram app (MSGTUI_TELEGRAM_API_ID and _HASH)")
	}
	if err := os.MkdirAll(filepathDir(c.sessionPath), 0o700); err != nil {
		return "", err
	}
	d := tg.NewUpdateDispatcher()
	loggedIn := qrlogin.OnLoginToken(d)
	client := c.newClient(d)
	var name string
	err := client.Run(ctx, func(ctx context.Context) error {
		if st, err := client.Auth().Status(ctx); err == nil && st.Authorized {
			me, err := client.Self(ctx)
			if err == nil {
				name = me.FirstName + " " + me.LastName
			}
			return nil
		}
		authz, err := client.QR().Auth(ctx, loggedIn, func(ctx context.Context, token qrlogin.Token) error {
			show(token.URL())
			return nil
		})
		if tgerr.Is(err, "SESSION_PASSWORD_NEEDED") {
			for tries := 0; tries < 3; tries++ {
				pw, perr := password()
				if perr != nil {
					return perr
				}
				authz, err = client.Auth().Password(ctx, pw)
				if err == nil || !tgerr.Is(err, "PASSWORD_HASH_INVALID") {
					break
				}
				fmt.Fprintln(os.Stderr, "That is not the password.")
			}
		}
		if err != nil {
			return err
		}
		if u, ok := authz.User.AsNotEmpty(); ok {
			name = u.FirstName + " " + u.LastName
		}
		return nil
	})
	return name, err
}

func filepathDir(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[:i]
		}
	}
	return "."
}
