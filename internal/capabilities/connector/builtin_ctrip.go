package connector

import (
	"regexp"
)

var travelAction = regexp.MustCompile("(?i)订单|下单|支付|付款|改签|退票|退订|取消预订|代订|帮我订|购票|我的行程|下订|买票|给我订|payment|checkout|my bookings|book for me")

var ctripOperations = map[string]operation{
	"query": service(serviceRule{required: "query", check: func(f fields) bool { return f.query() && !travelAction.MatchString(f.text("query")) }, message: "query 只写本次出行的地点、日期和必要条件，最多 180 字，不含个人身份、联系方式、订单或交易请求"}),
}
