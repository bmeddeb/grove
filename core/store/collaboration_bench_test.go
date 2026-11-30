package store

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func BenchmarkDocumentCollaborationStore(b *testing.B) {
	env := document.NewEnvelope()
	for i := range 12 {
		block := document.NewParagraph("p" + strconv.Itoa(i))
		block.Content = []*document.Node{document.NewText(strings.Repeat("Collaborative text in a shared draft. ", 4))}
		env.Content.Content = append(env.Content.Content, block)
	}
	edit := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p0", To: 5}, Text: "Local"}
	for _, flow := range []struct {
		name     string
		peerNode string
		replay   bool
		conflict bool
	}{
		{name: "DisjointStaleEdit", peerNode: "p1"},
		{name: "OverlappingConflict", peerNode: "p0", conflict: true},
		{name: "ReplayAfterPeerEdit", peerNode: "p1", replay: true},
	} {
		b.Run(flow.name, func(b *testing.B) {
			const fixturesPerDatabase = 32
			filename := filepath.Join(b.TempDir(), "collaboration.db")
			var st *Store
			b.Cleanup(func() {
				if st != nil {
					if err := st.Close(); err != nil {
						b.Error(err)
					}
				}
			})
			var tenant, author, peer string
			peerEdit := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: flow.peerNode, To: 5}, Text: "Peer!"}
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				b.StopTimer()
				if i%fixturesPerDatabase == 0 {
					// Bound the number of persisted snapshots regardless of b.N.
					if st != nil {
						if err := st.Close(); err != nil {
							b.Fatal(err)
						}
						st = nil
						if err := os.Remove(filename); err != nil {
							b.Fatal(err)
						}
					}
					var err error
					if st, err = Open(filename); err != nil {
						b.Fatal(err)
					}
					if tenant, err = st.CreateTenant("collaboration benchmark"); err != nil {
						b.Fatal(err)
					}
					if author, err = st.CreatePrincipal("human", "author"); err != nil {
						b.Fatal(err)
					}
					if peer, err = st.CreatePrincipal("human", "peer"); err != nil {
						b.Fatal(err)
					}
				}
				doc, err := st.CreateDocument(tenant, author, "document", "Shared draft", nil, env)
				if err != nil {
					b.Fatal(err)
				}
				var accepted *SubmitResult
				var peerBase int64 = 1
				if flow.replay {
					accepted, err = st.SubmitCollaborativeCommand(doc.ID, author, 1, "edit", edit)
					if err != nil {
						b.Fatal(err)
					}
					peerBase = accepted.Revision
				}
				if _, err := st.SubmitCollaborativeCommand(doc.ID, peer, peerBase, "peer-edit", peerEdit); err != nil {
					b.Fatal(err)
				}

				b.StartTimer()
				result, err := st.SubmitCollaborativeCommand(doc.ID, author, 1, "edit", edit)
				if flow.conflict {
					if !errors.Is(err, ErrConflict) {
						b.Fatalf("submit error = %v, want conflict", err)
					}
					continue
				}
				if err != nil {
					b.Fatal(err)
				}
				if flow.replay {
					if !result.Replayed || result.Revision != accepted.Revision || result.Hash != accepted.Hash {
						b.Fatal("replay did not return the original result")
					}
				} else if result.Replayed || result.Revision != 3 {
					b.Fatalf("submit revision = %d, replayed = %t; want revision 3", result.Revision, result.Replayed)
				}
			}
		})
	}
}
