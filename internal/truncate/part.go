package truncate

// Part returns one piece of a long text: at most limit characters from
// offset on, where that piece begins and ends, and how long the whole text
// is. Positions are characters (runes), so asking again with offset=to gives
// exactly the next piece. An offset outside the text gives an empty piece.
func Part(s string, offset, limit int) (text string, from, to, total int) {
	r := []rune(s)
	total = len(r)
	from = min(max(offset, 0), total)
	to = min(from+max(limit, 0), total)
	return string(r[from:to]), from, to, total
}
