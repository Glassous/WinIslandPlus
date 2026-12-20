package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

type word struct {
	At, Length int64
	Text       string
}
type verse struct {
	At    int64
	Text  string
	Words []word
}
type lyrics struct {
	Source string
	Lines  []verse
	Score  int
}

var (
	lrcTime  = regexp.MustCompile(`\[(\d{1,3}):(\d{1,2})(?:[.:](\d{1,3}))?\]`)
	yrcTime  = regexp.MustCompile(`^\[(\d+),\d+\]`)
	wordMark = regexp.MustCompile(`\((\d+),(\d+),\d+\)`)
	shiftTag = regexp.MustCompile(`(?i)\[offset:\s*([+-]?\d+)\]`)
)

func num(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }
func parse(raw string) []verse {
	var lines []verse
	var offset int64
	if f := shiftTag.FindStringSubmatch(raw); f != nil {
		offset = num(f[1])
	}
	for _, s := range strings.Split(strings.TrimPrefix(raw, "\ufeff"), "\n") {
		s = strings.TrimSpace(s)
		if f := yrcTime.FindStringSubmatch(s); f != nil {
			l := verse{At: num(f[1]) - offset}
			marks := wordMark.FindAllStringSubmatchIndex(s, -1)
			var b strings.Builder
			for j, m := range marks {
				end := len(s)
				if j+1 < len(marks) {
					end = marks[j+1][0]
				}
				w := word{num(s[m[2]:m[3]]) - offset, num(s[m[4]:m[5]]), s[m[1]:end]}
				l.Words = append(l.Words, w)
				b.WriteString(w.Text)
			}
			l.Text = b.String()
			if l.Text != "" {
				lines = append(lines, l)
			}
			continue
		}
		tags := lrcTime.FindAllStringSubmatch(s, -1)
		if len(tags) == 0 {
			continue
		}
		content := strings.TrimSpace(lrcTime.ReplaceAllString(s, ""))
		if content == "" {
			continue
		}
		for _, m := range tags {
			at := num(m[1])*60000 + num(m[2])*1000 + num((m[3] + "000")[:3]) - offset
			lines = append(lines, verse{At: at, Text: content})
		}
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].At < lines[j].At })
	return lines
}
func (l lyrics) current(pos int64) (verse, int64) {
	i := sort.Search(len(l.Lines), func(i int) bool { return l.Lines[i].At > pos })
	if i == 0 {
		return verse{}, 0
	}
	v := l.Lines[i-1]
	end := v.At + 5000
	if i < len(l.Lines) {
		end = l.Lines[i].At
	}
	return v, end
}
func norm(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}
func local(t track, dir string) lyrics {
	list, _ := os.ReadDir(dir)
	title, artist := norm(t.title), norm(t.artist)
	var best lyrics
	for _, f := range list {
		ext := filepath.Ext(f.Name())
		stem := norm(strings.TrimSuffix(f.Name(), ext))
		switch strings.ToLower(ext) {
		case ".lrc", ".yrc", ".txt":
		default:
			continue
		}
		score := 0
		if stem == title {
			score = 110
		} else if stem == artist+title || stem == title+artist {
			score = 120
		} else {
			continue
		}
		if strings.EqualFold(ext, ".yrc") {
			score++
		}
		if best.Score >= score {
			continue
		}
		info, e := f.Info()
		if e != nil || !info.Mode().IsRegular() || info.Size() > 2<<20 {
			continue
		}
		b, e := os.ReadFile(filepath.Join(dir, f.Name()))
		if e != nil {
			continue
		}
		if !utf8.Valid(b) {
			b, _ = simplifiedchinese.GB18030.NewDecoder().Bytes(b)
		}
		if lines := parse(string(b)); len(lines) > 0 {
			best = lyrics{"本地", lines, score}
		}
	}
	return best
}
func score(t track, title, artist string, duration int64) int {
	if norm(t.title) != norm(title) || norm(title) == "" {
		return 0
	}
	a, b := norm(t.artist), norm(artist)
	points := 60
	if a != "" && b != "" {
		if a == b {
			points += 25
		} else if strings.Contains(a, b) || strings.Contains(b, a) {
			points += 15
		} else {
			return 0
		}
	}
	if duration > 0 && t.duration > 0 {
		d := math.Abs(float64(duration - t.duration))
		if d > 12000 {
			return 0
		}
		points += max(0, 15-int(d/600))
	}
	return points
}
func fetch(ctx context.Context, endpoint, ref, body string, v any) bool {
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req, e := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(body))
	if e != nil {
		return false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) WinIslandPlus-MyGo/1.0")
	if ref != "" {
		req.Header.Set("Referer", ref)
	}
	if body != "" {
		if strings.HasPrefix(body, "{") {
			req.Header.Set("Content-Type", "application/json")
		} else {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	if ref == "https://music.163.com" {
		req.Header.Set("Cookie", "os=pc; appver=2.0.2")
	}
	res, e := http.DefaultClient.Do(req)
	if e != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == 200 && json.NewDecoder(io.LimitReader(res.Body, 3<<20)).Decode(v) == nil
}

type singer struct{ Name string }

func names(a []singer) string {
	var s []string
	for _, v := range a {
		s = append(s, v.Name)
	}
	return strings.Join(s, " ")
}
func netease(ctx context.Context, t track) lyrics {
	const host = "https://music.163.com"
	var data struct {
		Result struct {
			Songs []struct {
				Id, Duration int64
				Name         string
				Artists      []singer
			}
		}
	}
	fetch(ctx, host+"/api/search/get", host, "s="+url.QueryEscape(t.title+" "+t.artist)+"&type=1&limit=12&offset=0", &data)
	var id int64
	best := lyrics{Source: "网易云"}
	for _, s := range data.Result.Songs {
		if n := score(t, s.Name, names(s.Artists), s.Duration); n > best.Score {
			best.Score = n
			id = s.Id
		}
	}
	if id == 0 {
		return lyrics{}
	}
	for _, path := range []string{"/api/song/lyric/v1?cp=false&lv=0&kv=0&tv=0&rv=0&yv=0&ytv=0&yrv=0&id=", "/api/song/lyric?lv=-1&kv=-1&tv=-1&id="} {
		var song struct{ Yrc, Lrc struct{ Lyric string } }
		fetch(ctx, host+path+strconv.FormatInt(id, 10), host, "", &song)
		if lines := parse(song.Yrc.Lyric); len(lines) > 0 {
			best.Lines = lines
			best.Score += 4
			return best
		}
		if lines := parse(song.Lrc.Lyric); len(lines) > 0 {
			best.Lines = lines
			return best
		}
	}
	return lyrics{}
}
func qq(ctx context.Context, t track) lyrics {
	var data struct {
		Data struct {
			Song struct {
				List []struct {
					Songmid, Songname string
					Interval          int64
					Singer            []singer
				}
			}
		}
	}
	fetch(ctx, "https://c.y.qq.com/soso/fcgi-bin/client_search_cp?format=json&n=12&p=1&cr=1&g_tk=5381&t=0&w="+url.QueryEscape(t.title+" "+t.artist), "https://y.qq.com/", "", &data)
	var id string
	best := lyrics{Source: "QQ 音乐"}
	for _, s := range data.Data.Song.List {
		if n := score(t, html.UnescapeString(s.Songname), names(s.Singer), s.Interval*1000); n > best.Score {
			id = s.Songmid
			best.Score = n
		}
	}
	if id == "" {
		var music struct {
			Req struct {
				Data struct {
					Body struct {
						Song struct {
							List []struct {
								Mid, Name string
								Interval  int64
								Singer    []singer
							}
						}
					}
				}
			}
		}
		payload, _ := json.Marshal(map[string]any{"comm": map[string]any{"ct": 19, "cv": 1859, "uin": "0"}, "req": map[string]any{"method": "DoSearchForQQMusicDesktop", "module": "music.search.SearchCgiService", "param": map[string]any{"num_per_page": 10, "page_num": 1, "query": t.title + " " + t.artist, "search_type": 0}}})
		fetch(ctx, "https://u.y.qq.com/cgi-bin/musicu.fcg", "https://y.qq.com/", string(payload), &music)
		for _, s := range music.Req.Data.Body.Song.List {
			if n := score(t, html.UnescapeString(s.Name), names(s.Singer), s.Interval*1000); n > best.Score {
				id = s.Mid
				best.Score = n
			}
		}
	}
	if id == "" {
		return lyrics{}
	}
	var v struct{ Lyric string }
	fetch(ctx, "https://c.y.qq.com/lyric/fcgi-bin/fcg_query_lyric_new.fcg?format=json&g_tk=5381&inCharset=utf8&outCharset=utf-8&notice=0&platform=yqq.json&needNewCode=0&songmid="+url.QueryEscape(id), "https://y.qq.com/portal/player.html", "", &v)
	if b, e := base64.StdEncoding.DecodeString(v.Lyric); e == nil {
		v.Lyric = string(b)
	}
	best.Lines = parse(html.UnescapeString(v.Lyric))
	return best
}
func lrclib(ctx context.Context, t track) lyrics {
	var rows []struct {
		TrackName, ArtistName, SyncedLyrics string
		Duration                            float64
	}
	fetch(ctx, "https://lrclib.net/api/search?track_name="+url.QueryEscape(t.title)+"&artist_name="+url.QueryEscape(t.artist), "", "", &rows)
	best := lyrics{Source: "LRCLIB"}
	for _, s := range rows {
		if n := score(t, s.TrackName, s.ArtistName, int64(s.Duration*1000)); n > best.Score {
			if lines := parse(s.SyncedLyrics); len(lines) > 0 {
				best.Lines = lines
				best.Score = n
			}
		}
	}
	return best
}
func cachePath(t track) string {
	return filepath.Join(root, "cache", fmt.Sprintf("%x.json", sha256.Sum256([]byte(fmt.Sprintf("%s/%d", t.song(), t.duration/1000)))))
}
func resolve(ctx context.Context, t track, online, refresh bool, show func(lyrics)) {
	for _, dir := range []string{root, filepath.Join(os.Getenv("LOCALAPPDATA"), "WinIslandPlus-MyGo")} {
		if l := local(t, filepath.Join(dir, "lyrics")); len(l.Lines) > 0 {
			show(l)
			return
		}
	}
	file := cachePath(t)
	if !refresh {
		var cached lyrics
		if b, e := os.ReadFile(file); e == nil && json.Unmarshal(b, &cached) == nil && len(cached.Lines) > 0 {
			show(cached)
			return
		}
	}
	var best lyrics
	if online {
		ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
		defer cancel()
		jobs := []func(context.Context, track) lyrics{netease, qq, lrclib}
		results := make(chan lyrics, len(jobs))
		for _, fn := range jobs {
			go func() { results <- fn(ctx, t) }()
		}
		for range jobs {
			l := <-results
			if len(l.Lines) > 0 && l.Score > best.Score {
				best = l
				show(best)
			}
		}
	}
	if len(best.Lines) > 0 {
		_ = atomicSave(file, best)
	} else {
		show(lyrics{Source: "暂无匹配歌词"})
	}
}
