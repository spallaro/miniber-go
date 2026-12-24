package miniber

import (
	"math/big"
	"time"
)

// Times are counted in ticks, tenths of a microsecond, as the other MiniBer libraries count them:
// that is the precision of what is read and written.
const (
	ticksPerSecond = 10_000_000
	// The first and the last instant a time can be: years 1 to 9999, in ticks from 1970.
	minTicks = -621_355_968_000_000_000
	maxTicks = 2_534_023_007_999_999_999
)

// ReadUTCTime reads a UTCTime (X.680 47): YYMMDDhhmm[ss] followed by Z or a ±hhmm offset. Years
// 50-99 are 1950-1999, 00-49 are 2000-2049 (RFC 5280 4.1.2.5.1). The time has the offset from UTC
// it was written with.
func (n *Node) ReadUTCTime() (time.Time, error) {
	c, err := n.segmentedContents(TypeUTCTime, true)
	if err != nil {
		return time.Time{}, err
	}
	p := timeParser{text: c, node: n}
	yy := p.digits(2)
	year := 1900 + yy
	if yy < 50 {
		year = 2000 + yy
	}
	month := p.digits(2)
	day := p.digits(2)
	hour := p.digits(2)
	minute := p.digits(2)
	second := 0
	if p.hasDigit() {
		second = p.digits(2)
	}
	offset, _ := p.zone(true)
	p.end()
	return p.build(timeParts{year: year, month: month, day: day, hour: hour, minute: minute, second: second, offsetMinutes: offset})
}

// ReadGeneralizedTime reads a GeneralizedTime (X.680 46): YYYYMMDDhh[mm[ss]][.fraction],
// followed or not by Z or a ±hh[mm] offset. A fraction is of the last unit that is there, and is
// read to the tenth of a microsecond. A value without Z or offset is the local time of a zone
// that is not known: it is given as UTC.
func (n *Node) ReadGeneralizedTime() (time.Time, error) {
	c, err := n.segmentedContents(TypeGeneralizedTime, true)
	if err != nil {
		return time.Time{}, err
	}
	p := timeParser{text: c, node: n}
	year := p.digits(4)
	month := p.digits(2)
	day := p.digits(2)
	hour := p.digits(2)
	minute, second := 0, 0
	unit := int64(3600 * ticksPerSecond)
	if p.hasDigit() {
		minute = p.digits(2)
		unit = 60 * ticksPerSecond
		if p.hasDigit() {
			second = p.digits(2)
			unit = ticksPerSecond
		}
	}
	fraction := p.fraction(unit)
	offset, _ := p.zone(false)
	p.end()
	return p.build(timeParts{year: year, month: month, day: day, hour: hour, minute: minute, second: second,
		fractionTicks: fraction, offsetMinutes: offset})
}

// timeParser reads the text of a time. Once something is not valid it reads nothing more, and
// build gives the error.
type timeParser struct {
	text    []byte
	node    *Node
	pos     int
	invalid bool
}

func (p *timeParser) hasDigit() bool {
	return !p.invalid && p.pos < len(p.text) && p.text[p.pos] >= '0' && p.text[p.pos] <= '9'
}

func (p *timeParser) digits(count int) int {
	value := 0
	for i := 0; i < count; i++ {
		if !p.hasDigit() {
			p.invalid = true
			return 0
		}
		value = value*10 + int(p.text[p.pos]-'0')
		p.pos++
	}
	return value
}

// fraction reads the fraction of a unit, in ticks.
func (p *timeParser) fraction(unitTicks int64) int64 {
	if p.invalid || p.pos >= len(p.text) || (p.text[p.pos] != '.' && p.text[p.pos] != ',') {
		return 0
	}
	p.pos++
	if !p.hasDigit() {
		p.invalid = true
		return 0
	}
	start := p.pos
	for p.hasDigit() {
		p.pos++
	}
	// As precise as the other MiniBer libraries: the digits after the 28th change nothing.
	digits := p.text[start:min(p.pos, start+28)]
	value, _ := new(big.Int).SetString(string(digits), 10)
	value.Mul(value, big.NewInt(unitTicks))
	value.Quo(value, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(len(digits))), nil))
	return value.Int64()
}

// zone reads the offset from UTC, in minutes; false if there is none.
func (p *timeParser) zone(required bool) (int, bool) {
	if p.invalid {
		return 0, false
	}
	if p.pos >= len(p.text) {
		p.invalid = required
		return 0, false
	}
	sign := p.text[p.pos]
	if sign == 'Z' {
		p.pos++
		return 0, true
	}
	if sign != '+' && sign != '-' {
		p.invalid = true
		return 0, false
	}
	p.pos++
	hours := p.digits(2)
	minutes := 0
	if p.hasDigit() {
		minutes = p.digits(2)
	}
	if hours > 14 || minutes > 59 {
		p.invalid = true
		return 0, false
	}
	offset := hours*60 + minutes
	if sign == '-' {
		offset = -offset
	}
	return offset, true
}

func (p *timeParser) end() {
	if p.pos != len(p.text) {
		p.invalid = true
	}
}

func (p *timeParser) build(parts timeParts) (time.Time, error) {
	if !p.invalid {
		// Hour 24 is not accepted (X.680 allows it only for the end of a day in some profiles).
		if value, ok := buildTime(parts); ok {
			return value, nil
		}
	}
	return time.Time{}, parseErrorf("Invalid time value %s (offset %d).", forMessage(p.text), p.node.offset)
}

func daysInMonth(year, month int) int {
	switch month {
	case 2:
		if (year%4 == 0 && year%100 != 0) || year%400 == 0 {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

// timeParts are a date and a time of day at an offset from UTC, plus a fraction of a second in
// ticks.
type timeParts struct {
	year, month, day     int
	hour, minute, second int
	fractionTicks        int64
	offsetMinutes        int
}

// buildTime gives the time of a date and a time of day at an offset from UTC, plus a fraction;
// false if it is not a date, not a time of day, or not in the years 1 to 9999.
func buildTime(parts timeParts) (time.Time, bool) {
	year, month, day := parts.year, parts.month, parts.day
	hour, minute, second := parts.hour, parts.minute, parts.second
	fractionTicks, offsetMinutes := parts.fractionTicks, parts.offsetMinutes
	if year < 1 || year > 9999 || month < 1 || month > 12 || day < 1 || day > daysInMonth(year, month) ||
		hour > 23 || minute > 59 || second > 59 || offsetMinutes < -840 || offsetMinutes > 840 {
		return time.Time{}, false
	}
	seconds := time.Date(year, time.Month(month), day, hour, minute, second, 0, time.UTC).Unix() - int64(offsetMinutes)*60
	ticks := seconds * ticksPerSecond
	// The time itself must be in the years 1 to 9999, and so must it be with the fraction.
	if ticks < minTicks || ticks > maxTicks || ticks+fractionTicks > maxTicks {
		return time.Time{}, false
	}
	return timeOfTicks(ticks+fractionTicks, offsetMinutes), true
}

// timeOfTicks gives the time of ticks from 1970, at an offset from UTC.
func timeOfTicks(ticks int64, offsetMinutes int) time.Time {
	seconds := ticks / ticksPerSecond
	rest := ticks % ticksPerSecond
	if rest < 0 {
		seconds--
		rest += ticksPerSecond
	}
	value := time.Unix(seconds, rest*100).UTC()
	if offsetMinutes != 0 {
		value = value.In(time.FixedZone("", offsetMinutes*60))
	}
	return value
}
