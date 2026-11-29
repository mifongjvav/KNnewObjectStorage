package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"KNnewObjectStorage/internal/codemao"
	"KNnewObjectStorage/internal/model"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

type AccountsTab struct {
	c    *Controller
	Root fyne.CanvasObject

	listBox *fyne.Container
	addBtn  *widget.Button
	status  *widget.Label
}

func newAccountsTab(c *Controller) *AccountsTab {
	t := &AccountsTab{c: c}
	t.listBox = container.NewVBox()
	scroll := container.NewVScroll(t.listBox)
	t.addBtn = widget.NewButton("登录新账号", t.loginDialog)
	t.addBtn.Importance = widget.HighImportance
	t.status = widget.NewLabel("")
	t.status.Wrapping = fyne.TextWrapWord
	top := container.NewVBox(
		container.NewHBox(t.addBtn),
		widget.NewSeparator(),
	)
	t.Root = container.NewBorder(top, t.status, nil, nil, scroll)
	return t
}

func (t *AccountsTab) Refresh() {
	t.listBox.RemoveAll()
	accounts := t.c.Store.Accounts()
	activeID := t.c.Store.ActiveID()
	if len(accounts) == 0 {
		t.listBox.Add(wrappedLabel("还没有登录账号"))
		return
	}
	for _, a := range accounts {
		account := a
		active := account.UserID == activeID
		title := strings.TrimSpace(account.Nickname)
		if title == "" {
			title = "账号 " + account.UserID
		}
		subtitle := "ID: " + account.UserID
		tokenLine := wrappedLabel("令牌：" + maskToken(account.Token))
		var buttons []fyne.CanvasObject
		if !active {
			switchBtn := widget.NewButton("切换", func() {
				if err := t.c.Store.SetActiveAccount(account.UserID); err != nil {
					dialog.ShowError(err, t.c.Window)
					return
				}
				t.c.notify()
			})
			buttons = append(buttons, switchBtn)
		}
		refreshBtn := widget.NewButton("刷新令牌", func() {
			t.refreshToken(account)
		})
		refreshBtn.Importance = widget.LowImportance
		removeBtn := widget.NewButton("移除", func() {
			t.remove(account)
		})
		removeBtn.Importance = widget.DangerImportance
		buttons = append(buttons, refreshBtn, removeBtn)
		if active {
			badge := widget.NewLabelWithStyle("当前账号", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
			buttons = append([]fyne.CanvasObject{badge}, buttons...)
		}
		content := container.NewVBox(tokenLine, container.NewHBox(buttons...))
		card := widget.NewCard(title, subtitle, content)
		t.listBox.Add(card)
	}
}

func maskToken(token string) string {
	if len(token) <= 20 {
		return "******"
	}
	return token[:10] + "…" + token[len(token)-6:]
}

func (t *AccountsTab) loginDialog() {
	identity := widget.NewEntry()
	identity.SetPlaceHolder("手机号 / 邮箱 / 用户名")
	password := widget.NewPasswordEntry()
	password.SetPlaceHolder("密码（不会保存）")
	content := container.NewVBox(
		fieldRow("账号", identity),
		fieldRow("密码", password),
	)
	d := dialog.NewCustomConfirm("登录新账号", "登录", "取消", content, func(ok bool) {
		if !ok {
			return
		}
		id := strings.TrimSpace(identity.Text)
		pass := password.Text
		if id == "" || pass == "" {
			dialog.ShowError(errors.New("请输入账号和密码"), t.c.Window)
			return
		}
		t.addBtn.Disable()
		t.status.SetText("正在登录 " + id + " ...")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			res, err := codemao.Login(ctx, id, pass)
			fyne.Do(func() {
				t.addBtn.Enable()
				if err != nil {
					t.status.SetText("登录失败：" + err.Error())
					dialog.ShowError(err, t.c.Window)
					return
				}
				account := model.Account{
					UserID:   res.UserID,
					Nickname: res.Nickname,
					Phone:    res.Phone,
					Token:    res.Token,
					AddedAt:  time.Now(),
				}
				if err := t.c.Store.AddOrUpdateAccount(account); err != nil {
					t.status.SetText("保存账号失败：" + err.Error())
					dialog.ShowError(err, t.c.Window)
					return
				}
				t.status.SetText(fmt.Sprintf("已登录 %s (%s)", res.Nickname, res.UserID))
				t.c.notify()
			})
		}()
	}, t.c.Window)
	d.Show()
	d.Resize(fyne.NewSize(480, 320))
}

func (t *AccountsTab) refreshToken(account model.Account) {
	identity := widget.NewEntry()
	identity.SetPlaceHolder("手机号 / 邮箱 / 用户名")
	password := widget.NewPasswordEntry()
	password.SetPlaceHolder("密码（不会保存）")
	content := container.NewVBox(
		wrappedLabel("必须是同一账号。"),
		fieldRow("账号", identity),
		fieldRow("密码", password),
	)
	d := dialog.NewCustomConfirm("刷新令牌", "登录", "取消", content, func(ok bool) {
		if !ok {
			return
		}
		id := strings.TrimSpace(identity.Text)
		pass := password.Text
		if id == "" || pass == "" {
			dialog.ShowError(errors.New("请输入账号和密码"), t.c.Window)
			return
		}
		t.status.SetText("正在刷新令牌 ...")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			res, err := codemao.Login(ctx, id, pass)
			fyne.Do(func() {
				if err != nil {
					t.status.SetText("刷新令牌失败：" + err.Error())
					dialog.ShowError(err, t.c.Window)
					return
				}
				if res.UserID != account.UserID {
					err := fmt.Errorf("登录的账号 ID 是 %s，与当前账号 %s 不一致", res.UserID, account.UserID)
					t.status.SetText(err.Error())
					dialog.ShowError(err, t.c.Window)
					return
				}
				activeID := t.c.Store.ActiveID()
				updated := account
				updated.Token = res.Token
				updated.Nickname = res.Nickname
				updated.Phone = res.Phone
				if err := t.c.Store.AddOrUpdateAccount(updated); err != nil {
					dialog.ShowError(err, t.c.Window)
					return
				}
				if activeID != "" && activeID != updated.UserID {
					_ = t.c.Store.SetActiveAccount(activeID)
				}
				t.status.SetText("令牌已刷新：" + updated.Nickname)
				t.c.notify()
			})
		}()
	}, t.c.Window)
	d.Show()
	d.Resize(fyne.NewSize(480, 320))
}

func (t *AccountsTab) remove(account model.Account) {
	dialog.ShowConfirm("移除账号", fmt.Sprintf("确定移除 %s (%s)？\n本地索引会保留。", account.Nickname, account.UserID), func(ok bool) {
		if !ok {
			return
		}
		if err := t.c.Store.RemoveAccount(account.UserID); err != nil {
			dialog.ShowError(err, t.c.Window)
			return
		}
		t.status.SetText("已移除账号 " + account.UserID)
		t.c.notify()
	}, t.c.Window)
}
