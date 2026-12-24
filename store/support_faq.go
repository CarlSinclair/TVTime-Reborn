package store

import "github.com/CarlSinclair/csuit-libs/pages/faq"

// FAQ is the questions the support bot can answer without a person.
func (s *Store) FAQ() faq.Store {
	return faq.Store{DB: s.DB, Unindexed: true, Stamp: Now, MaxQuestion: 200, MaxAnswer: 3500}
}
