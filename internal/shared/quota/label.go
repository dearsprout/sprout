// Package quota recognizes billing signals in provider labels and messages.
package quota

import (
	"strings"
	"unicode"
)

// Exhausted reports a quota or payment failure without retaining provider text.
func Exhausted(text string) bool {
	// Compare snake_case labels, CamelCase labels and messages uniformly.
	s := strings.Map(func(r rune) rune {
		switch r {
		case '_', '-', ' ', '.':
			return -1
		}
		return unicode.ToLower(r)
	}, text)
	// DashScope's RateQuota is a throttle, unlike AllocationQuota.
	s = strings.ReplaceAll(s, "throttlingratequota", "")
	for _, phrase := range []string{
		"insufficientquota", "allocationquota", "quotaexhausted", "quotaexceeded", "exceededyourcurrentquota", "exceededcurrentquota", "insufficientbalance", "balanceinsufficient", "insufficientfunds",
		"insufficientcredit", "balanceexhausted", "creditbalanceistoolow",
		"billinghardlimitreached", "spendlimitexceeded", "organizationusagelimitexceeded",
		"arrearage", "arrears", "billoverdue", "budgetlimitexceeded",
		"欠费", "余额不足", "余额耗尽", "余额已耗尽", "额度不足", "额度耗尽",
		"额度已耗尽", "额度用完", "额度已用完", "额度用尽", "额度已用尽",
	} {
		if strings.Contains(s, phrase) {
			return true
		}
	}
	return false
}
