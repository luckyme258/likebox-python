package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type libraryItem struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Browser   string   `json:"browser"`
	Filename  string   `json:"filename"`
	IsPrimary bool     `json:"is_primary"`
	CreatedAt int64    `json:"created_at"`
	Total     int64    `json:"total"`
	Folders   int64    `json:"folders"`
	Tags      []string `json:"tags"`
}

type librariesPayload struct {
	Libraries []libraryItem `json:"libraries"`
	Primary   *int64        `json:"primary"`
}

// tagsList 对齐 Python 的 tags_list：按空白切分，空串给空数组而不是 nil。
func tagsList(value string) []string {
	tags := strings.Fields(value)
	if tags == nil {
		return []string{}
	}
	return tags
}

func buildLibraries(db *sql.DB) (librariesPayload, error) {
	payload := librariesPayload{Libraries: []libraryItem{}}

	// 先把基础行读完再关游标：连接池只有 1 条连接，边遍历边发新查询会自锁。
	rows, err := db.Query(
		`SELECT id, name, browser, filename, is_primary, created_at, tags
		   FROM libraries ORDER BY id`,
	)
	if err != nil {
		return payload, err
	}
	type libraryBase struct {
		item    libraryItem
		tagsRaw string
	}
	bases := []libraryBase{}
	for rows.Next() {
		var (
			base     libraryBase
			filename sql.NullString
			isPrim   int64
		)
		if err := rows.Scan(
			&base.item.ID, &base.item.Name, &base.item.Browser, &filename,
			&isPrim, &base.item.CreatedAt, &base.tagsRaw,
		); err != nil {
			rows.Close()
			return payload, err
		}
		base.item.IsPrimary = isPrim != 0
		if filename.Valid {
			base.item.Filename = filename.String
		}
		bases = append(bases, base)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return payload, err
	}
	rows.Close()

	for _, base := range bases {
		item := base.item
		if err := db.QueryRow(
			`SELECT COUNT(*) FROM bookmarks WHERE library_id = ?`, item.ID,
		).Scan(&item.Total); err != nil {
			return payload, err
		}
		if err := db.QueryRow(
			`SELECT COUNT(*) FROM folders WHERE library_id = ?`, item.ID,
		).Scan(&item.Folders); err != nil {
			return payload, err
		}
		item.Tags = tagsList(base.tagsRaw)
		payload.Libraries = append(payload.Libraries, item)
	}

	primary, err := primaryLibraryID(db)
	if err != nil {
		return payload, err
	}
	payload.Primary = primary
	return payload, nil
}

func primaryLibraryID(db *sql.DB) (*int64, error) {
	var id int64
	err := db.QueryRow(
		`SELECT id FROM libraries WHERE is_primary = 1 ORDER BY id LIMIT 1`,
	).Scan(&id)
	if err == nil {
		return &id, nil
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	err = db.QueryRow(`SELECT id FROM libraries ORDER BY id LIMIT 1`).Scan(&id)
	if err == nil {
		return &id, nil
	}
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return nil, err
}

func librariesJSON(db *sql.DB) (string, error) {
	payload, err := buildLibraries(db)
	if err != nil {
		return "", err
	}
	// HTTP 响应只需要是合法 JSON；字节级对齐只针对同步哈希，不针对接口。
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

func serve(db *sql.DB, addr string) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/libraries", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte(`{"error":"method not allowed"}`))
			return
		}
		body, err := librariesJSON(db)
		if err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(fmt.Sprintf(`{"error":%q}`, err.Error())))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	fmt.Printf("[probe] listening on http://%s\n", addr)
	if err := srv.ListenAndServe(); err != nil {
		die("监听失败: %v", err)
	}
}
