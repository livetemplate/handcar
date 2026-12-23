package library

import (
	"encoding/json"
	"path/filepath"
)

// PeopleFile is a store's record of the comments its owner's guests wrote. What
// a guest says is work for the agent, never evidence of the owner's taste.
const PeopleFile = "people.jsonl"

// PeopleRecord is one line of it: comment ID was written by Person.
type PeopleRecord struct {
	ID     string `json:"id"`
	Person string `json:"person"`
}

// CommentAuthors is the guest who wrote each comment of a store, by comment
// id. The owner's own are not in it. The first record of an id stands: who
// wrote a comment never changes.
func CommentAuthors(store string) map[string]string {
	out := map[string]string{}
	eachLine(filepath.Join(store, PeopleFile), func(b []byte) {
		var r PeopleRecord
		if json.Unmarshal(b, &r) == nil && r.ID != "" && r.Person != "" && out[r.ID] == "" {
			out[r.ID] = r.Person
		}
	})
	return out
}
