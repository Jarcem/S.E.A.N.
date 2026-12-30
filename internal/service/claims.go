package service

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Structured claim conflict detection. Two knowledge items only enter the rule
// path when both carry the same non-empty claim_key; their claim_value is then
// normalized (numeric/unit/date/negation) before comparison. Equal normalized
// values mean agreement (not a conflict); different normalized values are a
// contradiction detected by rule without any embedding similarity requirement.

func claimKeyCanonical(key string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(key)), " "))
}

// claimsConflict evaluates two structured claims. hit is true when both items
// share a non-empty claim_key; contradiction is true when their normalized
// values differ.
func claimsConflict(aKey, aValue, bKey, bValue string) (hit bool, contradiction bool) {
	ka := claimKeyCanonical(aKey)
	if ka == "" || ka != claimKeyCanonical(bKey) {
		return false, false
	}
	return true, normalizeClaimValue(aValue) != normalizeClaimValue(bValue)
}

var quantityRe = regexp.MustCompile(`^([+-]?\d+(?:\.\d+)?)\s*([a-zA-Z%µμ$¥]+|[\p{Han}]+)?$`)

type unitDef struct {
	dim    string
	factor float64
}

// unitAliases maps unit spellings (lowercased) to a dimension and a factor to
// that dimension's base unit. Conversions let e.g. "1 day" and "24 hours" (or
// "1 GB" and "1024 MB") compare equal after normalization.
var unitAliases = map[string]unitDef{
	// time (base: second)
	"ms": {"s", 0.001}, "millisecond": {"s", 0.001}, "milliseconds": {"s", 0.001}, "毫秒": {"s", 0.001},
	"s": {"s", 1}, "sec": {"s", 1}, "secs": {"s", 1}, "second": {"s", 1}, "seconds": {"s", 1}, "秒": {"s", 1},
	"min": {"s", 60}, "mins": {"s", 60}, "minute": {"s", 60}, "minutes": {"s", 60}, "分钟": {"s", 60},
	"h": {"s", 3600}, "hr": {"s", 3600}, "hrs": {"s", 3600}, "hour": {"s", 3600}, "hours": {"s", 3600}, "小时": {"s", 3600},
	"d": {"s", 86400}, "day": {"s", 86400}, "days": {"s", 86400}, "天": {"s", 86400}, "日": {"s", 86400},
	"w": {"s", 604800}, "week": {"s", 604800}, "weeks": {"s", 604800}, "周": {"s", 604800}, "星期": {"s", 604800},
	"mo": {"s", 2629800}, "month": {"s", 2629800}, "months": {"s", 2629800}, "月": {"s", 2629800},
	"y": {"s", 31557600}, "year": {"s", 31557600}, "years": {"s", 31557600}, "年": {"s", 31557600},
	// data size (base: byte)
	"b": {"b", 1}, "byte": {"b", 1}, "bytes": {"b", 1}, "字节": {"b", 1},
	"kb": {"b", 1024}, "kib": {"b", 1024}, "千字节": {"b", 1024},
	"mb": {"b", 1024 * 1024}, "mib": {"b", 1024 * 1024}, "兆字节": {"b", 1024 * 1024},
	"gb": {"b", 1024 * 1024 * 1024}, "gib": {"b", 1024 * 1024 * 1024},
	"tb": {"b", 1024 * 1024 * 1024 * 1024}, "tib": {"b", 1024 * 1024 * 1024 * 1024},
	// mass (base: kilogram)
	"g": {"kg", 0.001}, "gram": {"kg", 0.001}, "grams": {"kg", 0.001}, "克": {"kg", 0.001},
	"kg": {"kg", 1}, "kilogram": {"kg", 1}, "kilograms": {"kg", 1}, "千克": {"kg", 1}, "公斤": {"kg", 1},
	"lb": {"kg", 0.45359237}, "lbs": {"kg", 0.45359237}, "pound": {"kg", 0.45359237}, "pounds": {"kg", 0.45359237},
	"oz": {"kg", 0.028349523125}, "ounce": {"kg", 0.028349523125}, "ounces": {"kg", 0.028349523125},
	// length (base: metre)
	"mm": {"m", 0.001}, "millimeter": {"m", 0.001}, "millimeters": {"m", 0.001}, "毫米": {"m", 0.001},
	"cm": {"m", 0.01}, "centimeter": {"m", 0.01}, "centimeters": {"m", 0.01}, "厘米": {"m", 0.01},
	"m": {"m", 1}, "meter": {"m", 1}, "meters": {"m", 1}, "米": {"m", 1},
	"km": {"m", 1000}, "kilometer": {"m", 1000}, "kilometers": {"m", 1000}, "公里": {"m", 1000}, "千米": {"m", 1000},
	// percentage / currency (kept in their own dimensions)
	"%": {"%", 1}, "percent": {"%", 1}, "pct": {"%", 1}, "百分比": {"%", 1},
	"$": {"usd", 1}, "usd": {"usd", 1}, "dollar": {"usd", 1}, "dollars": {"usd", 1}, "美元": {"usd", 1},
	"¥": {"cny", 1}, "cny": {"cny", 1}, "rmb": {"cny", 1}, "yuan": {"cny", 1}, "元": {"cny", 1}, "人民币": {"cny", 1},
}

var dateLayouts = []string{
	"2006-01-02", "2006-1-2",
	"2006/01/02", "2006/1/2",
	"2006.01.02", "2006.1.2",
	"2006-01-02 15:04:05", "2006-1-2 15:04:05",
	"2006-01-02T15:04:05Z07:00", time.RFC3339Nano, time.RFC3339,
	"2006年1月2日",
	"Jan 2, 2006", "January 2, 2006", "Jan 2 2006", "January 2 2006",
	"2 Jan 2006", "02 Jan 2006", "2 January 2006", "02 January 2006",
}

var negationWordPrefixes = []string{
	"is not ", "are not ", "was not ", "were not ",
	"does not ", "do not ", "did not ", "cannot ", "can not ",
	"isn't ", "aren't ", "wasn't ", "weren't ",
	"doesn't ", "don't ", "didn't ", "can't ", "won't ",
	"not ", "no ", "never ", "without ", "non-",
}

var negationHanPrefixes = []string{
	"不得", "不能", "不是", "禁止", "没有", "无需", "不用", "无需", "不", "非", "未", "无", "否",
}

// canonicalValues maps common boolean/status spellings to one canonical form.
// Negated forms share the "!" prefix produced by the negation normalizer, so
// e.g. "disabled", "not enabled" and "未启用" all normalize to "!enabled".
var canonicalValues = map[string]string{
	"true": "true", "yes": "true", "y": "true", "on": "true", "是": "true",
	"false": "false", "no": "false", "n": "false", "off": "false", "否": "false",
	"enabled": "enabled", "启用": "enabled", "开启": "enabled",
	"allowed": "allowed", "permitted": "allowed", "允许": "allowed",
	"disabled": "!enabled", "禁用": "!enabled", "关闭": "!enabled",
	"forbidden": "!allowed", "prohibited": "!allowed", "禁止": "!allowed",
	"required": "required", "mandatory": "required", "必须": "required",
	"optional": "optional", "可选": "optional",
}

func normalizeDate(v string) (string, bool) {
	candidate := strings.TrimSpace(v)
	if strings.Contains(candidate, "年") && strings.Contains(candidate, "月") {
		candidate = strings.NewReplacer("年", "-", "月", "-", "日", "", "号", "").Replace(candidate)
	}
	for _, layout := range dateLayouts {
		t, err := time.Parse(layout, candidate)
		if err != nil {
			continue
		}
		t = t.UTC()
		if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0 {
			return t.Format("2006-01-02"), true
		}
		return t.Format(time.RFC3339), true
	}
	return "", false
}

func formatNumber(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	// Round to 9 decimal places to absorb binary floating-point noise from unit
	// conversions (e.g. 100ms vs 0.1s).
	f = math.Round(f*1e9) / 1e9
	if f == 0 {
		f = 0
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func normalizeQuantity(v string) (string, bool) {
	candidate := strings.TrimSpace(v)
	if strings.HasPrefix(candidate, "$") {
		candidate = strings.TrimSpace(candidate[1:]) + " usd"
	} else if strings.HasPrefix(candidate, "¥") || strings.HasPrefix(candidate, "￥") {
		candidate = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(candidate, "¥"), "￥")) + " cny"
	}
	candidate = strings.ReplaceAll(candidate, ",", "")
	m := quantityRe.FindStringSubmatch(candidate)
	if m == nil {
		return "", false
	}
	num, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return "", false
	}
	unit := strings.ToLower(strings.TrimSpace(m[2]))
	if unit == "" {
		return "num:" + formatNumber(num), true
	}
	if def, ok := unitAliases[unit]; ok {
		return "num:" + formatNumber(num*def.factor) + def.dim, true
	}
	return "num:" + formatNumber(num) + unit, true
}

// normalizeClaimValue canonicalizes a claim value so equivalent numeric,
// unit, date, boolean and negation forms compare equal while genuinely
// different values (including "required" vs "not required") stay distinct.
func normalizeClaimValue(raw string) string {
	v := strings.TrimSpace(raw)
	v = strings.Trim(v, "\"'`“”‘’")
	v = strings.ToLower(strings.Join(strings.Fields(v), " "))
	v = strings.TrimRight(v, "。.;；")
	if v == "" {
		return ""
	}
	if canonical, ok := canonicalValues[v]; ok {
		return canonical
	}
	for _, p := range negationWordPrefixes {
		if strings.HasPrefix(v, p) {
			rest := strings.TrimSpace(v[len(p):])
			if rest == "" {
				continue
			}
			n := normalizeClaimValue(rest)
			if strings.HasPrefix(n, "!") {
				return strings.TrimPrefix(n, "!")
			}
			return "!" + n
		}
	}
	for _, p := range negationHanPrefixes {
		if strings.HasPrefix(v, p) && len(v) > len(p) {
			rest := strings.TrimSpace(v[len(p):])
			if rest == "" {
				continue
			}
			n := normalizeClaimValue(rest)
			if strings.HasPrefix(n, "!") {
				return strings.TrimPrefix(n, "!")
			}
			return "!" + n
		}
	}
	if d, ok := normalizeDate(v); ok {
		return "date:" + d
	}
	if q, ok := normalizeQuantity(v); ok {
		return q
	}
	return v
}
