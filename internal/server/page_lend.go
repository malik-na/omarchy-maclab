package server

// "Lend a Mac", readable by anyone (signed out or signed in), and what People
// adds for Requests to lend and caps. The page opens with the Test machine
// rule, the table of what the lab may and may not do, and the terms. Below
// them: signed out, the one install command (`install/lab`, which runs `lab
// lend`) and a link to Sign in; signed in with leave to lend, the cap count
// and that same command; without leave, a Request to lend to send, waiting or
// declined.

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/omacom/omarchy-maclab/internal/web"
)

func init() {
	addPage("GET /lend", web.Anyone, (*Server).pLend)
	addPage("POST /lend/request", web.SignedIn, (*Server).pRequestToLend)
	addPage("POST /lend/request/withdraw", web.SignedIn, (*Server).pWithdrawRequest)
	addPage("POST /people/{id}/request/approve", web.Maintainers, onPerson(func(s *Server, r *http.Request, k knownPerson) error {
		return s.answerRequest(r, k, true, "")
	}))
	addPage("POST /people/{id}/request/decline", web.Maintainers, onPerson(func(s *Server, r *http.Request, k knownPerson) error {
		return s.answerRequest(r, k, false, r.PostFormValue("reason"))
	}))
	addPage("POST /people/{id}/cap", web.Maintainers, onPerson(func(s *Server, r *http.Request, k knownPerson) error {
		macs, err := strconv.Atoi(r.PostFormValue("macs"))
		if err != nil {
			return refuse(http.StatusUnprocessableEntity, "A cap is a number of Macs.")
		}
		return s.raiseCap(r, k, macs)
	}))
}

// lendAsked is a Request to lend as its own person sees it.
type lendAsked struct {
	When, Model, Reason string
}

type lendPage struct {
	Terms      web.Text
	Address    string // the Lab address, as the page names it
	InstallURL string // <Lab address>/install/lab
	SignedIn   bool
	Refused    string
	// Leave is whether the signed-in person has leave to lend. Without it,
	// Waiting is their request no Maintainer has answered and Declined the one
	// a Maintainer declined; with neither the page asks for one.
	Leave    bool
	Waiting  *lendAsked
	Declined *lendAsked
	Models   []lendModel
	Model    string
	// Lends counts toward Cap, which is 0 for a Maintainer; AtCap leaves no
	// room for another Mac.
	Lends, Cap int
	AtCap      bool
}

func (s *Server) pLend(w http.ResponseWriter, r *http.Request) {
	s.showLend(w, r, http.StatusOK, nil)
}

// showLend renders "Lend a Mac" for whoever is looking; change sets what an
// action adds to it.
func (s *Server) showLend(w http.ResponseWriter, r *http.Request, status int, change func(*lendPage)) {
	p := PersonOf(r)
	base := s.publicBase(r)
	page := &lendPage{
		Terms:      web.Terms(),
		Address:    base,
		InstallURL: base + "/install/lab",
		SignedIn:   p != nil,
	}
	if p != nil {
		s.expireJoinCommands()
		page.Leave = p.MayLend()
		page.Models = lendModels()
		page.Model = r.FormValue("model")
		if page.Leave {
			l, err := s.lendsOf(*p)
			if err != nil {
				s.pageFailed(w, err)
				return
			}
			page.Lends, page.Cap = len(l.Macs), l.Cap
			page.AtCap = l.Cap != 0 && len(l.Macs) >= l.Cap
		} else {
			switch q, err := s.store.lastRequest(p.AccountID); {
			case errors.Is(err, sql.ErrNoRows):
			case err != nil:
				s.pageFailed(w, err)
				return
			case q.State == requestWaiting:
				page.Waiting = &lendAsked{When: utcMinute(q.Asked), Model: q.ModelName()}
			case q.State == requestDeclined:
				page.Declined = &lendAsked{When: utcMinute(q.Answered), Model: q.ModelName(), Reason: q.Reason}
				if page.Model == "" {
					page.Model = q.Model
				}
			}
		}
	}
	if change != nil {
		change(page)
	}
	s.render(w, r, "lend", web.Page{Title: "Lend a Mac", Nav: "lend", Status: status, Data: page})
}

// lendDone answers an action on "Lend a Mac": back to the page, or the page
// itself saying why the lab refused.
func (s *Server) lendDone(w http.ResponseWriter, r *http.Request, err error) {
	var no *refusal
	switch {
	case err == nil:
		http.Redirect(w, r, s.basePath()+"/lend", http.StatusSeeOther)
	case errors.As(err, &no):
		s.showLend(w, r, no.code, func(page *lendPage) { page.Refused = no.msg })
	default:
		s.log.Printf("Lend a Mac, %s: %v", r.URL.Path, err)
		s.showLend(w, r, http.StatusInternalServerError, func(page *lendPage) { page.Refused = "The lab couldn't do that." })
	}
}

func (s *Server) pRequestToLend(w http.ResponseWriter, r *http.Request) {
	s.lendDone(w, r, s.requestToLend(r, r.PostFormValue("model"), r.PostFormValue("note"), r.PostFormValue("contact")))
}

func (s *Server) pWithdrawRequest(w http.ResponseWriter, r *http.Request) {
	if !s.sure(w, r, "Withdraw: your Request to lend is taken back", "/lend") {
		return
	}
	s.lendDone(w, r, s.withdrawRequest(r))
}
