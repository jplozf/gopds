package main

import (
	"context"
	"database/sql"
	"encoding/json" // Added for JSON parsing
	"encoding/xml"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"

	_ "github.com/mattn/go-sqlite3" // SQLite driver
)

// --- Configuration ---

// Config holds all application configuration parameters.
type Config struct {
	Title     string            `json:"Title"`
	Port      string            `json:"Port"`
	CertFile  string            `json:"CertFile"`
	KeyFile   string            `json:"KeyFile"`
	LogFile   string            `json:"LogFile"`
	Libraries map[string]string `json:"Libraries"`
	Users     map[string]string `json:"Users"`
}

// Global configuration variable
var appConfig Config

// calibreLibraries maps a user-friendly name to the absolute path of each Calibre library folder.
// This map will be populated from the configuration file.
var calibreLibraries = make(map[string]string)

// users stores username to token mappings.
var users = make(map[string]string)

// loadConfig reads configuration from a JSON file.
func loadConfig(filePath string) error {
	file, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("failed to open config file %s: %w", filePath, err)
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	if err := decoder.Decode(&appConfig); err != nil {
		return fmt.Errorf("failed to decode config file %s: %w", filePath, err)
	}

	// Populate global maps from loaded config
	calibreLibraries = appConfig.Libraries
	users = appConfig.Users

	if len(calibreLibraries) == 0 {
		return fmt.Errorf("no Calibre libraries found in %s. Please ensure the file is correctly formatted.", filePath)
	}
	if len(users) == 0 {
		return fmt.Errorf("no users found in %s. Please ensure the file is correctly formatted.", filePath)
	}

	log.Printf("Loaded configuration from %s", filePath)
	return nil
}

// --- OPDS Feed Structures (simplified for initial setup) ---
// These structs will be expanded as we implement more features.
type Feed struct {
	XMLName xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
	Title   string   `xml:"title"`
	ID      string   `xml:"id"`
	Updated string   `xml:"updated"`
	Link    []Link   `xml:"link"`
	Entry   []Entry  `xml:"entry"`
}

type Link struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
	Type string `xml:"type,attr"`
}

type Entry struct {
	Title   string   `xml:"title"`
	ID      string   `xml:"id"`
	Updated string   `xml:"updated"`
	Author  Author   `xml:"author"`
	Link    []Link   `xml:"link"`
	Content Content  `xml:"content"`
}

type Author struct {
	Name string `xml:"name"`
}

type Content struct {
	Type string `xml:"type,attr"`
	Body string `xml:",chardata"`
}

// --- Database connections ---
var dbs = make(map[string]*sql.DB)

func initDBs() {
	for name, path := range calibreLibraries {
		dbPath := filepath.Join(path, "metadata.db")
		db, err := sql.Open("sqlite3", dbPath)
		if err != nil {
			log.Printf("WARNING: Failed to open database for '%s' at %s: %v", name, dbPath, err)
			continue // Skip this database but continue with others
		}
		if err = db.Ping(); err != nil {
			log.Printf("WARNING: Failed to connect to database for '%s' at %s: %v", name, dbPath, err)
			db.Close() // Close the failed connection
			continue
		}
		dbs[name] = db
		log.Printf("Successfully connected to Calibre database '%s' at %s", name, dbPath)
	}

	if len(dbs) == 0 {
		errorMessage := "No Calibre databases could be opened. Please check your 'calibreLibraries' configuration in config.json and ensure the paths are correct and accessible."
		fmt.Fprintln(os.Stderr, "FATAL ERROR: " + errorMessage)
		log.Fatalf(errorMessage)
	}
}

// getDB retrieves the database connection for a given library name.
func getDB(libraryName string) (*sql.DB, error) {
	db, ok := dbs[libraryName]
	if !ok {
		return nil, fmt.Errorf("database for library '%s' not found", libraryName)
	}
	return db, nil
}

func closeAllDBs() {
	for name := range dbs {
		dbs[name].Close()
	}
}

func main() {
	// Get user's home directory
	homeDir, err := os.UserHomeDir()
	if err != nil {
		log.Fatalf("Failed to get user home directory: %v", err)
	}

	// Define the hidden config directory
	configDir := filepath.Join(homeDir, ".gopds")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		log.Fatalf("Failed to create config directory: %v", err)
	}

	// Define path for config file
	configFile := filepath.Join(configDir, "config.json")

	

	// Load configuration from config.json
    if err := loadConfig(configFile); err != nil {
        fmt.Fprintf(os.Stderr, "Error loading configuration from %s: %v.\nPlease ensure your config.json is correctly formatted and all paths are valid.\n", configFile, err)
        os.Exit(1)
    }

	// Define paths for cert, key and log files from config
	certFile := filepath.Join(configDir, appConfig.CertFile)
	keyFile := filepath.Join(configDir, appConfig.KeyFile)
	logFile := filepath.Join(configDir, appConfig.LogFile)

	// Configure logging
	logFileHandler, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0666)
	if err != nil {
		log.Fatalf("Failed to open log file: %v", err)
	}
	log.SetOutput(logFileHandler)

	initDBs()
	defer closeAllDBs()

	// Register protected routes with token as a path parameter
	http.HandleFunc("/{token}/opds/{library}", tokenAuth(opdsFeedHandler))
	http.HandleFunc("/{token}/web/{library}", tokenAuth(webHandler))
	http.HandleFunc("/{token}/cover/{library}/{id}", tokenAuth(coverHandler))
	http.HandleFunc("/{token}/file/{library}/{id}/{format}", tokenAuth(fileHandler))
	http.HandleFunc("/{token}/opds/{library}/opensearch", tokenAuth(opensearchHandler))

	log.Printf("OPDS server starting on HTTPS port %s", appConfig.Port)
	log.Fatal(http.ListenAndServeTLS(appConfig.Port, certFile, keyFile, nil))
}

// tokenAuth is a middleware that performs token-based authentication via URL path parameter.
func tokenAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := r.PathValue("token")
		if token == "" {
			http.Error(w, "Unauthorized: Token missing", http.StatusUnauthorized)
			return
		}

		// Check if the token exists in our loaded users map
		var userName string
		tokenFound := false
		for name, storedToken := range users {
			if storedToken == token {
				tokenFound = true
				userName = name
				break
			}
		}

		if !tokenFound {
			http.Error(w, "Unauthorized: Invalid token", http.StatusUnauthorized)
			return
		}

		log.Printf("User '%s' connected from %s", userName, r.RemoteAddr)

		// Add user information to the request context
		ctx := context.WithValue(r.Context(), "userName", userName)

		// Authentication successful, proceed to the next handler
		next.ServeHTTP(w, r.WithContext(ctx))
	}
}
