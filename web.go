package main

import (
	"html/template"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
)

const pageSize = 24

type WebBook struct {
	ID       int
	Title    string
	Authors  string
	HasCover bool
	Formats  []string
}

type WebPage struct {
	Title    string
	Library  string
	Token    string
	Query    string
	Books    []WebBook
	Total    int
	Page     int
	PrevPage int
	NextPage int
	HasPrev  bool
	HasNext  bool
}

var pageTmpl = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="fr">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} - {{.Library}}</title>
<style>
  :root { --bg:#fafaf8; --fg:#222; --card:#fff; --muted:#777; --accent:#8a3b12; --border:#e4e0d8; }
  @media (prefers-color-scheme: dark) {
    :root { --bg:#1b1b1a; --fg:#eee; --card:#262625; --muted:#999; --accent:#e0a070; --border:#3a3a38; }
  }
  * { box-sizing: border-box; }
  body { margin:0; font-family: system-ui, sans-serif; background:var(--bg); color:var(--fg); }
  header { display:flex; flex-wrap:wrap; gap:1rem; align-items:center; justify-content:space-between;
           padding:1rem 1.5rem; border-bottom:1px solid var(--border); }
  h1 { margin:0; font-size:1.3rem; }
  form { display:flex; gap:.5rem; }
  input[type=search] { padding:.45rem .7rem; border:1px solid var(--border); border-radius:6px;
                       background:var(--card); color:var(--fg); min-width:14rem; }
  button { padding:.45rem .9rem; border:0; border-radius:6px; background:var(--accent); color:#fff; cursor:pointer; }
  main { padding:1.5rem; }
  .count { color:var(--muted); margin-bottom:1rem; }
  .grid { display:grid; grid-template-columns:repeat(auto-fill,minmax(160px,1fr)); gap:1.2rem; }
  .card { background:var(--card); border:1px solid var(--border); border-radius:8px; overflow:hidden;
          display:flex; flex-direction:column; }
  .cover { aspect-ratio:2/3; background:var(--border); display:flex; align-items:center; justify-content:center;
           color:var(--muted); font-size:.85rem; text-align:center; padding:.5rem; }
  .cover img { width:100%; height:100%; object-fit:cover; display:block; }
  .info { padding:.6rem .7rem .8rem; display:flex; flex-direction:column; gap:.25rem; }
  .title { font-weight:600; font-size:.92rem; line-height:1.25; }
  .author { color:var(--muted); font-size:.82rem; }
  .formats { display:flex; flex-wrap:wrap; gap:.3rem; margin-top:.3rem; }
  .formats a { font-size:.72rem; padding:.15rem .45rem; border:1px solid var(--accent); border-radius:4px;
               color:var(--accent); text-decoration:none; }
  .formats a:hover { background:var(--accent); color:#fff; }
  nav.pager { display:flex; justify-content:center; gap:1.5rem; margin-top:2rem; align-items:center; }
  nav.pager a { color:var(--accent); text-decoration:none; font-weight:600; }
</style>
</head>
<body>
<header>
  <h1>📚 {{.Library}}</h1>
  <form method="get">
    <input type="search" name="q" value="{{.Query}}" placeholder="Titre ou auteur…">
    <button type="submit">Rechercher</button>
  </form>
</header>
<main>
  <div class="count">{{.Total}} livre(s){{if .Query}} pour « {{.Query}} »{{end}}</div>
  <div class="grid">
  {{range .Books}}{{$id := .ID}}
    <article class="card">
      <div class="cover">
        {{if .HasCover}}<img loading="lazy" src="/{{$.Token}}/cover/{{$.Library}}/{{.ID}}" alt="Couverture de {{.Title}}">
        {{else}}Pas de couverture{{end}}
      </div>
      <div class="info">
        <div class="title">{{.Title}}</div>
        <div class="author">{{.Authors}}</div>
        <div class="formats">
          {{range .Formats}}<a href="/{{$.Token}}/file/{{$.Library}}/{{$id}}/{{.}}">{{.}}</a>{{end}}
        </div>
      </div>
    </article>
  {{else}}
    <p>Aucun livre trouvé.</p>
  {{end}}
  </div>
  <nav class="pager">
    {{if .HasPrev}}<a href="?q={{.Query}}&page={{.PrevPage}}">← Précédent</a>{{end}}
    <span>Page {{.Page}}</span>
    {{if .HasNext}}<a href="?q={{.Query}}&page={{.NextPage}}">Suivant →</a>{{end}}
  </nav>
</main>
</body>
</html>`))

// webHandler affiche la bibliothèque sous forme de page HTML.
func webHandler(w http.ResponseWriter, r *http.Request) {
	libraryName := r.PathValue("library")
	token := r.PathValue("token")

	db, err := getDB(libraryName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	q := strings.TrimSpace(r.URL.Query().Get("q"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	like := "%" + q + "%"

	const where = `WHERE b.title LIKE ? OR EXISTS (
		SELECT 1 FROM books_authors_link l JOIN authors a ON a.id = l.author
		WHERE l.book = b.id AND a.name LIKE ?)`

	var total int
	if err := db.QueryRow("SELECT COUNT(*) FROM books b "+where, like, like).Scan(&total); err != nil {
		http.Error(w, "Database query failed", http.StatusInternalServerError)
		log.Printf("Count error for '%s': %v", libraryName, err)
		return
	}

	rows, err := db.Query(`
		SELECT b.id, b.title, b.has_cover,
		  COALESCE((SELECT GROUP_CONCAT(a.name, ' & ')
		            FROM books_authors_link l JOIN authors a ON a.id = l.author
		            WHERE l.book = b.id), ''),
		  COALESCE((SELECT GROUP_CONCAT(d.format, ',') FROM data d WHERE d.book = b.id), '')
		FROM books b `+where+` ORDER BY b.timestamp DESC LIMIT ? OFFSET ?`,
		like, like, pageSize, (page-1)*pageSize)
	if err != nil {
		http.Error(w, "Database query failed", http.StatusInternalServerError)
		log.Printf("Query error for '%s': %v", libraryName, err)
		return
	}
	defer rows.Close()

	var books []WebBook
	for rows.Next() {
		var b WebBook
		var hasCover bool
		var authors, formats string
		if err := rows.Scan(&b.ID, &b.Title, &hasCover, &authors, &formats); err != nil {
			log.Printf("Scan error for '%s': %v", libraryName, err)
			continue
		}
		b.HasCover = hasCover
		// Calibre remplace les virgules par « | » dans les noms d'auteurs
		b.Authors = strings.ReplaceAll(authors, "|", ",")
		if formats != "" {
			b.Formats = strings.Split(formats, ",")
		}
		books = append(books, b)
	}

	title := appConfig.Title
	if title == "" {
		title = "gopds"
	}

	data := WebPage{
		Title:    title,
		Library:  libraryName,
		Token:    token,
		Query:    q,
		Books:    books,
		Total:    total,
		Page:     page,
		PrevPage: page - 1,
		NextPage: page + 1,
		HasPrev:  page > 1,
		HasNext:  page*pageSize < total,
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pageTmpl.Execute(w, data); err != nil {
		log.Printf("Template error for '%s': %v", libraryName, err)
	}
}

// coverHandler sert l'image cover.jpg d'un livre.
func coverHandler(w http.ResponseWriter, r *http.Request) {
	libraryName := r.PathValue("library")
	bookID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid book ID", http.StatusBadRequest)
		return
	}
	db, err := getDB(libraryName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	var bookPath string
	if err := db.QueryRow("SELECT path FROM books WHERE id = ?", bookID).Scan(&bookPath); err != nil {
		http.Error(w, "Book not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, filepath.Join(calibreLibraries[libraryName], bookPath, "cover.jpg"))
}

// fileHandler sert un livre dans un format donné (EPUB, PDF, MOBI…).
func fileHandler(w http.ResponseWriter, r *http.Request) {
	libraryName := r.PathValue("library")
	format := r.PathValue("format")
	bookID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid book ID", http.StatusBadRequest)
		return
	}
	db, err := getDB(libraryName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	var bookPath, fileName, title string
	err = db.QueryRow(`SELECT b.path, d.name, b.title FROM books b
		JOIN data d ON d.book = b.id
		WHERE b.id = ? AND UPPER(d.format) = UPPER(?)`, bookID, format).Scan(&bookPath, &fileName, &title)
	if err != nil {
		http.Error(w, "Book or format not found", http.StatusNotFound)
		return
	}

	userName, _ := r.Context().Value("userName").(string)
	log.Printf("User '%s' downloaded '%s' (ID: %d, %s) from '%s'", userName, title, bookID, format, libraryName)

	full := filepath.Join(calibreLibraries[libraryName], bookPath, fileName+"."+strings.ToLower(format))
	http.ServeFile(w, r, full)
}
