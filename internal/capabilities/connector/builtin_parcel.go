package connector

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
)

var trackingNumber = regexp.MustCompile("^[0-9A-Za-z-]{5,48}$")
var phoneNumber = regexp.MustCompile("^1[0-9]{10}$")

const priceCodes = "shunfeng jd debangkuaidi yuantong zhongtong shentong yunda ems"
const timeCodes = priceCodes + " shunfengkuaiyun jtexpress kuayue emsguoji youzhengguonei youzhengguoji zhaijisong zhimakaimen lianbangkuaidi tiandihuayu annengwuliu jinguangsudikuaijian jiayunmeiwuliu"

var parcelOperations = map[string]operation{
	"query_trace": parcelNumber("phone"),
	"auto_number": parcelNumber(""),
	"estimate_price": service(serviceRule{required: "kuaidicom recAddr sendAddr weight", check: func(f fields) bool {
		return slices.Contains(strings.Fields(priceCodes), f.text("kuaidicom")) && f.line("recAddr", 100) && f.line("sendAddr", 100) && f.number("weight", 0.001, 10000, false)
	}, message: "kuaidicom 仅支持 " + priceCodes + "，recAddr 和 sendAddr 填收寄地区，weight 填公斤数"}),
	"estimate_time":               parcelTime(false),
	"estimate_time_with_logistic": parcelTime(true),
}

func parcelNumber(opt string) operation {
	return service(serviceRule{required: "kuaidiNum", optional: opt, check: func(f fields) bool {
		return trackingNumber.MatchString(f.text("kuaidiNum")) && (f["phone"] == nil || phoneNumber.MatchString(f.text("phone")))
	}, message: "kuaidiNum 填快递单号字符串，查询轨迹时顺丰、顺丰快运和中通需要收件或寄件人的 11 位手机号 phone"})
}

func parcelTime(logistic bool) operation {
	req := "kuaidicom from to expType"
	if logistic {
		req += " logistic"
	}
	return service(serviceRule{required: req, optional: "orderTime", before: func(f fields) error {
		if logistic {
			var rows []fields
			if json.Unmarshal(f["logistic"], &rows) != nil || len(rows) < 1 || len(rows) > 20 || len(f["logistic"]) > 4096 {
				return invalid("logistic 传 1–20 条轨迹，不超过 4096 字节")
			}
			for _, r := range rows {
				_, err := time.Parse(time.DateTime, r.text("time"))
				if !r.shape("time context status", "") || err != nil || !validLine(r.text("context"), 300) || !validLine(r.text("status"), 40) {
					return invalid("每条轨迹只填 time、context、status")
				}
			}
		}
		if f["orderTime"] != nil {
			if _, err := time.Parse(time.DateTime, f.text("orderTime")); err != nil {
				return invalid("orderTime 格式为 YYYY-MM-DD HH:mm:ss")
			}
		}

		return nil
	}, check: func(f fields) bool {
		return f.line("from", 100) && f.line("to", 100) && f.line("expType", 30) && slices.Contains(strings.Fields(timeCodes), f.text("kuaidicom"))
	}, message: "请传 " + req + "，kuaidicom 支持 " + timeCodes})
}
