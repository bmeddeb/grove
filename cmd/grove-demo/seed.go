package main

import (
	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/service"
	"github.com/bmeddeb/grove/core/store"
	"github.com/bmeddeb/grove/core/workbook"
)

type person struct {
	Subject string `json:"subject"`
	ID      string `json:"id"`
	Name    string `json:"name"`
}

type sampleUnit struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func seed(svc *service.Service) (*demoHost, error) {
	st := svc.Store
	tenant, err := st.CreateTenant("Grove demo")
	if err != nil {
		return nil, err
	}
	owner, err := st.CreatePrincipal("human", "Demo setup")
	if err != nil {
		return nil, err
	}
	doc, err := st.CreateDocument(tenant, owner, "document", "Field notes", nil, sampleDocument())
	if err != nil {
		return nil, err
	}
	book, err := st.CreateWorkbook(tenant, owner, "Launch budget", nil, sampleWorkbook())
	if err != nil {
		return nil, err
	}

	host := &demoHost{
		auth:     auth.Adapter{Store: st, Tokens: svc.Tokens},
		issuer:   "grove-local-demo:" + tenant,
		document: summarize(doc),
		workbook: summarize(book),
		people:   []person{{Subject: "maya", Name: "Maya Chen"}, {Subject: "jon", Name: "Jon Bell"}},
	}
	for i := range host.people {
		if err := createPerson(st, host.issuer, owner, doc.ID, book.ID, &host.people[i]); err != nil {
			return nil, err
		}
	}
	host.agentID, err = st.CreatePrincipal("agent", "Grove Agent")
	if err != nil {
		return nil, err
	}
	if err := st.GrantPermission(doc.ID, host.agentID, "editor", owner); err != nil {
		return nil, err
	}
	// Seed a second revision and a comment through the same service used by the UI.
	if _, err := svc.Submit(doc.ID, host.people[0].ID, 1, "demo-intro", document.Command{
		Type: document.CmdInsertText, Target: document.Target{NodeID: "intro", From: 0, To: 0},
		Text: "We’re taking a more focused approach to launch. ",
	}); err != nil {
		return nil, err
	}
	if _, err := svc.CreateComment(doc.ID, host.people[0].ID, nil, "Should we add a target timeline for the pilot?", "", 0); err != nil {
		return nil, err
	}
	return host, nil
}

func createPerson(st *store.Store, issuer, owner, docID, bookID string, p *person) error {
	id, err := st.CreatePrincipal("human", p.Name)
	if err != nil {
		return err
	}
	p.ID = id
	if err := st.MapExternalIdentity(issuer, p.Subject, id); err != nil {
		return err
	}
	for _, unit := range []string{docID, bookID} {
		if err := st.GrantPermission(unit, id, "editor", owner); err != nil {
			return err
		}
	}
	return nil
}

func summarize(unit *store.Unit) sampleUnit {
	return sampleUnit{ID: unit.ID, Title: unit.Title}
}

func sampleDocument() *document.Envelope {
	doc := document.NewEnvelope()
	title := document.NewHeading("title", 1)
	title.Content = []*document.Node{document.NewText("A quieter launch")}
	intro := document.NewParagraph("intro")
	intro.Content = []*document.Node{document.NewText("Instead of a broad release, we’ll start with a small, well-supported pilot. This gives us space to learn, iterate, and arrive at a stronger rollout.")}
	pilot := document.NewParagraph("pilot")
	pilot.Content = []*document.Node{document.NewText("Start with one team and a short feedback loop.")}
	heading := document.NewHeading("before", 2)
	heading.Content = []*document.Node{document.NewText("Before the pilot")}
	closing := document.NewParagraph("closing")
	closing.Content = []*document.Node{document.NewText("Agree on scope, success criteria, and how to collect feedback. Share what we learn during the pilot before bringing in more teams.")}
	doc.Content.Content = []*document.Node{title, intro, pilot, heading, closing}
	return doc
}

func sampleWorkbook() *workbook.Envelope {
	book := workbook.NewEnvelope()
	sheet := book.Content.Sheets[0]
	sheet.Name = "Budget"
	for row, values := range [][]any{
		{"Item", "Quantity", "Unit cost", "Total"},
		{"Workshop", 1, 1200},
		{"Travel", 3, 350},
		{"Supplies", 5, 80},
		{"Total"},
	} {
		for col, value := range values {
			sheet.Cells = append(sheet.Cells, &workbook.Cell{Row: row, Col: col, Value: value})
		}
	}
	for row, formula := range []string{"=B2*C2", "=B3*C3", "=B4*C4", "=SUM(D2:D4)"} {
		sheet.Cells = append(sheet.Cells, &workbook.Cell{Row: row + 1, Col: 3, Formula: formula})
	}
	return book
}
