package main

// Dans main.go :
//   1. supprimer l'ancienne fonction opdsFeedHandler
//   2. struct Content : Body string `xml:",chardata"`
//   3. ajouter la route :
//        http.HandleFunc("/{token}/opds/{library}/opensearch", tokenAuth(opensearchHandler))

import (
	"encoding/xml"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const opdsPageSize = 50

const opdsAtomType = "application/atom+xml;profile=opds-catalog;kind=acquisition"

var mimeByFormat = map[string]string{
	"epub": "application/epub+zip",
	"pdf":  "application/pdf",
	"mobi": "application/x-mobipocket-ebook",
	"azw3": "application/x-mobi8-ebook",
	"fb2":  "application/x-fictionbook+xml",
	"cbz":  "application/vnd.comicbook+zip",
	"txt":  "text/plain",
}

func mimeFor(format string) string {
	if m, ok := mimeByFormat[strings.ToLower(format)]; ok {
		return m
	}
	return "application/octet-stream"
}

// parseCalibreTime convertit "2020-05-01 12:34:56+00:00" en time.Time (RFC 3339).
func parseCalibreTime(s string) time.Time {
	s = strings.Replace(strings.TrimSpace(s), " ", "T", 1)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	return time.Now()
}

// opdsFeedHandler sert le catalogue OPDS (paginé, avec recherche ?q=).
func opdsFeedHandler(w http.ResponseWriter, r *http.Request) {
	libraryName := r.PathValue("library")
	token := r.PathValue("token")

	db, err := getDB(libraryName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		log.Printf("Error getting DB for library '%s': %v", libraryName, err)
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
  								   							 					 						 		 									 							 					 									 			SELECT b.id, b.title, b.timestamp, b.has_cover,
  								   							 					 						 		 									 							 					 									 					  COALESCE((SELECT GROUP_CONCAT(a.name, ' & ')
  								   							 					 						 		 									 							 					 									 					  		            FROM books_authors_link l JOIN authors a ON a.id = l.author
  								   							 					 						 		 									 							 					 									 					  		            		            WHERE l.book = b.id), ''),
  								   							 					 						 		 									 							 					 									 					  		            		            		  COALESCE((SELECT GROUP_CONCAT(d.format, ',') FROM data d WHERE d.book = b.id), '')
  								   							 					 						 		 									 							 					 									 					  		            		            		  		FROM books b `+where+` ORDER BY b.timestamp DESC, b.id LIMIT ? OFFSET ?`,
		like, like, opdsPageSize, (page-1)*opdsPageSize)
	if err != nil {
		http.Error(w, "Database query failed", http.StatusInternalServerError)
		log.Printf("Error querying books for library '%s': %v", libraryName, err)
		return
	}
	defer rows.Close()

	lib := url.PathEscape(libraryName)
	base := "/" + url.PathEscape(token)
	var entries []Entry

	for rows.Next() {
		var id int
		var title, ts, authors, formats string
		var hasCover bool
		if err := rows.Scan(&id, &title, &ts, &hasCover, &authors, &formats); err != nil {
			log.Printf("Error scanning book row for library '%s': %v", libraryName, err)
			continue
		}
		authors = strings.ReplaceAll(authors, "|", ",")
		if authors == "" {
			authors = "Auteur inconnu"
		}

		var links []Link
		if hasCover {
			cover := fmt.Sprintf("%s/cover/%s/%d", base, lib, id)
			links = append(links,
				Link{Rel: "http://opds-spec.org/image", Href: cover, Type: "image/jpeg"},
				Link{Rel: "http://opds-spec.org/image/thumbnail", Href: cover, Type: "image/jpeg"},
			)
		}
		if formats != "" {
			for _, f := range strings.Split(formats, ",") {
				links = append(links, Link{
					Rel:  "http://opds-spec.org/acquisition",
					Href: fmt.Sprintf("%s/file/%s/%d/%s", base, lib, id, url.PathEscape(f)),
					Type: mimeFor(f),
				})
			}
		}

		entries = append(entries, Entry{
			Title:   title,
			ID:      fmt.Sprintf("urn:calibre:%s:%d", libraryName, id),
			Updated: parseCalibreTime(ts).Format(time.RFC3339),
			Author:  Author{Name: authors},
			Link:    links,
			Content: Content{Type: "text", Body: authors},
		})
	}
	if err := rows.Err(); err != nil {
		log.Printf("Rows error for library '%s': %v", libraryName, err)
	}

	self := fmt.Sprintf("%s/opds/%s", base, lib)
	pageURL := func(p int) string {
		u := fmt.Sprintf("%s?page=%d", self, p)
		if q != "" {
			u += "&q=" + url.QueryEscape(q)
		}
		return u
	}

	feedLinks := []Link{
		{Rel: "self", Href: pageURL(page), Type: opdsAtomType},
		{Rel: "start", Href: self, Type: opdsAtomType},
		// Recherche : description OpenSearch + modèle d'URL direct
		{Rel: "search", Href: self + "/opensearch", Type: "application/opensearchdescription+xml"},
		{Rel: "search", Href: self + "?q={searchTerms}", Type: "application/atom+xml"},
	}
	if page > 1 {
		feedLinks = append(feedLinks,
			Link{Rel: "first", Href: pageURL(1), Type: opdsAtomType},
			Link{Rel: "previous", Href: pageURL(page - 1), Type: opdsAtomType},
		)
	}
	if page*opdsPageSize < total {
		feedLinks = append(feedLinks, Link{Rel: "next", Href: pageURL(page + 1), Type: opdsAtomType})
	}

	title := fmt.Sprintf("%s (%d livres)", libraryName, total)
	if q != "" {
		title = fmt.Sprintf("Recherche « %s » dans %s (%d résultats)", q, libraryName, total)
	}

	feed := Feed{
		Title:   title,
		ID:      fmt.Sprintf("urn:calibre:catalog:%s", libraryName),
		Updated: time.Now().Format(time.RFC3339),
		Link:    feedLinks,
		Entry:   entries,
	}

	w.Header().Set("Content-Type", "application/atom+xml;profile=opds-catalog;kind=acquisition;charset=utf-8")
	w.Write([]byte(xml.Header))
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(feed); err != nil {
		log.Printf("Error encoding XML for library '%s': %v", libraryName, err)
	}
}

// opensearchHandler sert le document de description OpenSearch.
func opensearchHandler(w http.ResponseWriter, r *http.Request) {
	libraryName := r.PathValue("library")
	token := r.PathValue("token")
	if _, err := getDB(libraryName); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	tmpl := fmt.Sprintf("https://%s/%s/opds/%s?q={searchTerms}",
		r.Host, url.PathEscape(token), url.PathEscape(libraryName))

	w.Header().Set("Content-Type", "application/opensearchdescription+xml; charset=utf-8")
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
  								   							 					 						 		 									 							 					 									 					  		            		            		  													 			 																										 																																																								 																											 														 																												 					 												 								 											 		<OpenSearchDescription xmlns="http://a9.com/-/spec/opensearch/1.1/">
  								   							 					 						 		 									 							 					 									 					  		            		            		  													 			 																										 																																																								 																											 														 																												 					 												 								 											 		  <ShortName>gopds</ShortName>
  								   							 					 						 		 									 							 					 									 					  		            		            		  													 			 																										 																																																								 																											 														 																												 					 												 								 											 		    <Description>Recherche par titre ou auteur</Description>
  								   							 					 						 		 									 							 					 									 					  		            		            		  													 			 																										 																																																								 																											 														 																												 					 												 								 											 		      <InputEncoding>UTF-8</InputEncoding>
  								   							 					 						 		 									 							 					 									 					  		            		            		  													 			 																										 																																																								 																											 														 																												 					 												 								 											 		        <Url type="application/atom+xml" template="%s"/>
  								   							 					 						 		 									 							 					 									 					  		            		            		  													 			 																										 																																																								 																											 														 																												 					 												 								 											 		        </OpenSearchDescription>
  								   							 					 						 		 									 							 					 									 					  		            		            		  													 			 																										 																																																								 																											 														 																												 					 												 								 											 		        `, tmpl)
}
