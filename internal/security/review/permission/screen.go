package permission

import "regexp"

// Classify the host-bound method or DOM target, never a conversation.
var screenOperation = regexp.MustCompile(`(?i)\bpay\b|password|passwd|passphrase|payment|checkout|purchase|(?:^|[._-])pay(?:$|[._-]|[A-Z])|(?:reset|delete|change|update|edit|manage|modify|switch|recover)[ ._-]?account|account[ ._-]?(?:reset|delete|change|update|edit|manage|modify|switch|recover)|支付|付款|密码|修改账号|修改账户|账号变更|账户变更|购买|结算|下单|银行卡|验证码|口令|注销|重置密码|passcode|credit.?card|one.?time|security.?code|sign.?in|登录|注册`)

func RequiresScreen(target string) bool { return screenOperation.MatchString(target) }
