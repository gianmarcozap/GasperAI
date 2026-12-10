package memorin

import (
	"bytes"
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/gianmarcozap/GasperAI/internal/state"
)

func nonEmptyTrimmed(value string) bool {
	return strings.TrimSpace(value) != ""
}

func regularFile(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular(), nil
}

type memorinVector struct {
	Model  string    `json:"model"`
	Values []float64 `json:"values"`
}

func (v memorinVector) serialized() string {
	if len(v.Values) == 0 {
		return ""
	}
	data, _ := json.Marshal(v.Values)
	return string(data)
}

func parseMemorinSearch(command string, args []string) (string, string, float64, error) {
	if (len(args) != 1 && len(args) != 5) || !nonEmptyTrimmed(args[0]) || len(args[0]) > 400 {
		return "", "", 0, fmt.Errorf("%s search requires QUERY [--vector FILE --min-score SCORE]", command)
	}
	query := strings.TrimSpace(args[0])
	if len(args) == 1 {
		return query, "", 0, nil
	}
	if args[1] != "--vector" || !nonEmptyTrimmed(args[2]) || args[3] != "--min-score" {
		return "", "", 0, fmt.Errorf("%s search requires --vector FILE followed by --min-score SCORE", command)
	}
	score, err := strconv.ParseFloat(args[4], 64)
	if err != nil || !(score > 0 && score <= 1) {
		return "", "", 0, errors.New("--min-score must be greater than zero and at most one")
	}
	return query, args[2], score, nil
}

func loadMemorinVector(root, filename string) (memorinVector, error) {
	var vector memorinVector
	if !filepath.IsLocal(filename) {
		return vector, errors.New("memory vector must be a regular workspace file")
	}
	workspace, err := state.CanonicalLocation(root)
	if err != nil {
		return vector, err
	}
	path := filepath.Join(workspace, filename)
	if err := state.RequireUnredirected(path); err != nil {
		return vector, err
	}
	regular, err := regularFile(path)
	if err != nil {
		return vector, err
	}
	if !regular {
		return vector, errors.New("memory vector must be a regular workspace file")
	}
	f, err := os.Open(path)
	if err != nil {
		return vector, err
	}
	defer f.Close()
	const maxSize = 65536
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return vector, err
	}
	if len(data) > maxSize {
		return vector, errors.New("memory vector exceeds 64 KiB")
	}
	// Windows PowerShell 5.1 can emit a UTF-8 byte-order mark.
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	if err := json.Unmarshal(data, &vector); err != nil {
		return vector, fmt.Errorf("decode memory vector: %w", err)
	}
	vector.Model = strings.TrimSpace(vector.Model)
	if vector.Model == "" || len(vector.Model) > 160 || len(vector.Values) < 2 || len(vector.Values) > 2048 {
		return vector, errors.New("memory vector requires a model ID and 2–2048 values")
	}
	var norm float64
	for _, v := range vector.Values {
		norm = math.Hypot(norm, v)
	}
	if norm == 0 || math.IsInf(norm, 0) || math.IsNaN(norm) {
		return vector, errors.New("memory vector must have a finite nonzero norm")
	}
	for i := range vector.Values {
		vector.Values[i] /= norm
	}
	return vector, nil
}

// Exclude superseded records before ranking; convert cosine distance to
// relevance using max(0, 1 - distance/2).
func searchSemanticMemorin(db *sql.DB, vector memorinVector, minScore float64) (Matches, error) {
	result := Matches{Mode: "semantic", Matches: []Note{}}
	rows, err := db.Query("SELECT "+memorinColumns+",n.vector FROM notes n WHERE "+memorinCurrentPredicate+
		" AND n.model=? AND n.dimensions=? ORDER BY n.id DESC LIMIT 1001", vector.Model, len(vector.Values))
	if err != nil {
		return result, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
		if count > 1000 {
			return result, errors.New("semantic candidate limit reached; refine the lexical search")
		}
		var note Note
		var encoded string
		if err := rows.Scan(&note.Topic, &note.Title, &note.Note, &note.Revision, &encoded); err != nil {
			return result, err
		}
		var candidate []float64
		if err := json.Unmarshal([]byte(encoded), &candidate); err != nil || len(candidate) != len(vector.Values) {
			return result, errors.New("invalid stored memory vector")
		}
		var dot float64
		for i, value := range candidate {
			dot += value * vector.Values[i]
		}
		distance := 1 - max(-1.0, min(1.0, dot))
		score := max(0.0, 1.0-distance/2.0)
		if score >= minScore {
			note.Score = &score
			result.Matches = append(result.Matches, note)
		}
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	slices.SortFunc(result.Matches, func(a, b Note) int {
		if order := cmp.Compare(*b.Score, *a.Score); order != 0 {
			return order
		}
		return cmp.Compare(a.Topic, b.Topic)
	})
	if len(result.Matches) > 3 {
		result.Matches = result.Matches[:3]
	}
	return result, nil
}
