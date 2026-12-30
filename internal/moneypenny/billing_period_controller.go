package moneypenny

import (
	"bytes"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/eldelto/core/internal/collections"
	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/validate"
	"github.com/eldelto/core/web"
	"github.com/go-chi/chi/v5"
	"github.com/starfederation/datastar-go/datastar"
)

var (
	billingPeriodTemplate  = templater.GetP("billingPeriod.html")
	billingPeriodsTemplate = templater.GetP("billingPeriods.html")
	budgetPotsTemplate     = templater.GetP("budgetPots.html")
	budgetPotTemplate      = templater.GetP("budgetPot.html")
)

func NewBillingPeriodController(store *storage.Storage) chi.Router {
	r := chi.NewRouter()
	r.Get("/", errorHandlers.Handle(listBillingPeriodsHandler(store)))
	r.Get("/{billingPeriodID}", errorHandlers.Handle(getBillingPeriodHandler(store)))
	r.Get("/{billingPeriodID}/sse", errorHandlers.Handle(getBillingPeriodSSEHandler(store)))
	r.Get("/current", errorHandlers.Handle(currentBillingPeriodHandler(store)))

	r.Get("/{billingPeriodID}/budgetPot",
		errorHandlers.Handle(listBudgetPotsHandler(store)))
	r.Get("/{billingPeriodID}/budgetPot/sse",
		errorHandlers.Handle(listBudgetPotsSSEHandler(store)))
	r.Post("/{billingPeriodID}/budgetPot",
		errorHandlers.Handle(createBudgetPotHandler(store)))
	// r.Put("/{periodID}/budgetPot/{budgetPotID}",
	//errorHandlers.Handle(updateBudgetPotHandler(service)))
	r.Get("/{billingPeriodID}/budgetPot/{budgetPotCategory}",
		errorHandlers.Handle(budgetPotHandler(store)))
	r.Delete("/{billingPeriodID}/budgetPot/{budgetPotCategory}",
		errorHandlers.Handle(deleteBudgetPotHandler(store)))

	r.Post("/{billingPeriodID}/transfer", errorHandlers.Handle(createTransferHandler(store)))
	r.Delete("/{billingPeriodID}/transfer/{transferID}", errorHandlers.Handle(deleteTransferHandler(store)))

	// web.CRUD[*BudgetPot](r, "/{periodID}", "budgetPot")

	return r
}

func listBillingPeriodsHandler(store *storage.Storage) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := web.UserIDFromURLParam(r)
		if err != nil {
			return err
		}

		var bps []*BillingPeriod
		err = store.Read(func(tx storage.ReadTx) error {
			bps, err = listBillingPeriods(r.Context(), tx, userID)
			return err
		})
		if err != nil {
			return err
		}

		return billingPeriodsTemplate.Execute(w, bps)
	}
}

type budgetPotView struct {
	BudgetPot
	Spent EuroCent
}

type budgetPotForm struct {
	CategoryName string
	Amount       EuroCent
}

type transferForm struct {
	CategoryName web.FormSelect
	Amount       EuroCent
	Description  string
	Date         web.Date
}

type billingPeriodData struct {
	BP            *BillingPeriod
	BudgetPots    []budgetPotView
	Today         string
	BudgetPotForm budgetPotForm
	TransferForm  transferForm
}

func categories(bp *BillingPeriod) []string {
	categories := collections.NewSet[string]()
	for _, p := range bp.BudgetPots {
		categories.Add(p.CategoryName)
	}

	res := categories.Slice()
	slices.Sort(res)
	return res
}

func spent(bp *BillingPeriod, p BudgetPot) EuroCent {
	var spent EuroCent
	for _, t := range bp.Transfers {
		if t.CategoryName == p.CategoryName {
			spent += t.Amount
		}
	}

	return spent
}

func makeBudgetPotView(bp *BillingPeriod) []budgetPotView {
	vs := make([]budgetPotView, len(bp.BudgetPots))
	for i, p := range bp.BudgetPots {
		vs[i] = budgetPotView{
			BudgetPot: p,
			Spent:     spent(bp, p),
		}
	}

	return vs
}

func getBillingPeriodHandler(store *storage.Storage) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := web.UserIDFromURLParam(r)
		if err != nil {
			return err
		}

		id, err := web.URLParamAsUUID(r, "billingPeriodID")
		if err != nil {
			return err
		}

		var bp *BillingPeriod
		err = store.Read(func(tx storage.ReadTx) error {
			bp, err = getBillingPeriod(r.Context(), tx, userID, BillingPeriodID(id))
			return err
		})
		if err != nil {
			return err
		}

		now := time.Now()

		data := billingPeriodData{
			BP:         bp,
			BudgetPots: makeBudgetPotView(bp),
			Today:      now.Format(time.DateOnly),
		}
		data.TransferForm.CategoryName.Options = categories(bp)
		data.TransferForm.Date = web.Date(now)

		return billingPeriodTemplate.Execute(w, data)
	}
}

type Resource[D storage.Storable, I validate.Validatable, O any] struct {
	BasePath   string
	Name       string
	Data       D
	InputForm  I
	OutputForm O
}

// Abstract steps
// LIST -
// GET - Parse the IDs from URL
// POST
// PUT
// DELETE

func getBillingPeriodSSEHandler(store *storage.Storage) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := web.UserIDFromURLParam(r)
		if err != nil {
			return err
		}

		id, err := web.URLParamAsUUID(r, "billingPeriodID")
		if err != nil {
			return err
		}

		var bp *BillingPeriod
		err = store.Read(func(tx storage.ReadTx) error {
			bp, err = getBillingPeriod(r.Context(), tx, userID, BillingPeriodID(id))
			return err
		})
		if err != nil {
			return err
		}

		now := time.Now()

		data := billingPeriodData{
			BP:         bp,
			BudgetPots: makeBudgetPotView(bp),
			Today:      now.Format(time.DateOnly),
		}
		data.TransferForm.CategoryName.Options = categories(bp)
		data.TransferForm.Date = web.Date(now)

		sse := datastar.NewSSE(w, r)

		// TODO:
		// - Multiple types
		// - Brotli compression
		// - Check permissions continuously
		// - Skip initial state push if nothing changed
		// - Replace data
		// - State different than listening bucket
		return storage.OnChange[*BillingPeriod](r.Context(), bp,
			func(state, bp *BillingPeriod) (*BillingPeriod, error) {
				data.BP = bp
				data.BudgetPots = makeBudgetPotView(bp)
				data.TransferForm.CategoryName.Options = categories(bp)

				buf := bytes.Buffer{}
				if err := billingPeriodTemplate.Execute(&buf, data); err != nil {
					return state, err
				}

				sse.PatchElements(buf.String())
				return bp, err
			})
	}
}

func currentBillingPeriodHandler(store *storage.Storage) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := web.UserIDFromURLParam(r)
		if err != nil {
			return err
		}

		var bp *BillingPeriod
		err = store.Read(func(tx storage.ReadTx) error {
			bp, err = currentBillingPeriod(r.Context(), tx, userID)
			return err
		})
		switch {
		case errors.Is(err, storage.ErrNotFound):
			err = store.Write(func(tx storage.WriteTx) error {
				bp, err = createNextBillingPeriod(r.Context(), tx, userID)
				return err
			})
			if err != nil {
				return err
			}
		case err != nil:
			return err
		}

		http.Redirect(w, r, bp.ID.String(), http.StatusSeeOther)
		return nil
	}
}

func listBudgetPotsHandler(store *storage.Storage) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := web.UserIDFromURLParam(r)
		if err != nil {
			return err
		}

		id, err := web.URLParamAsUUID(r, "billingPeriodID")
		if err != nil {
			return err
		}

		var bp *BillingPeriod
		err = store.Read(func(tx storage.ReadTx) error {
			bp, err = getBillingPeriod(r.Context(), tx, userID, BillingPeriodID(id))
			return err
		})
		if err != nil {
			return err
		}

		now := time.Now()

		data := billingPeriodData{
			BP:         bp,
			BudgetPots: makeBudgetPotView(bp),
			Today:      now.Format(time.DateOnly),
		}
		data.TransferForm.CategoryName.Options = categories(bp)
		data.TransferForm.Date = web.Date(now)

		return budgetPotsTemplate.Execute(w, data)
	}
}

func listBudgetPotsSSEHandler(store *storage.Storage) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := web.UserIDFromURLParam(r)
		if err != nil {
			return err
		}

		id, err := web.URLParamAsUUID(r, "billingPeriodID")
		if err != nil {
			return err
		}

		var bp *BillingPeriod
		err = store.Read(func(tx storage.ReadTx) error {
			bp, err = getBillingPeriod(r.Context(), tx, userID, BillingPeriodID(id))
			return err
		})
		if err != nil {
			return err
		}

		now := time.Now()

		data := billingPeriodData{
			BP:         bp,
			BudgetPots: makeBudgetPotView(bp),
			Today:      now.Format(time.DateOnly),
		}
		data.TransferForm.CategoryName.Options = categories(bp)
		data.TransferForm.Date = web.Date(now)

		sse := datastar.NewSSE(w, r)

		return storage.OnChange[*BillingPeriod](r.Context(), bp,
			func(state, bp *BillingPeriod) (*BillingPeriod, error) {
				data.BP = bp
				data.BudgetPots = makeBudgetPotView(bp)
				data.TransferForm.CategoryName.Options = categories(bp)
				data.TransferForm.Date = web.Date(now)

				buf := bytes.Buffer{}
				if err := budgetPotsTemplate.Execute(&buf, data); err != nil {
					return state, err
				}

				sse.PatchElements(buf.String())
				return bp, err
			})
	}
}

func createBudgetPotHandler(store *storage.Storage) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := web.UserIDFromURLParam(r)
		if err != nil {
			return err
		}

		id, err := web.URLParamAsUUID(r, "billingPeriodID")
		if err != nil {
			return err
		}

		var form budgetPotForm
		if err := web.ParseForm(r, &form); err != nil {
			return err
		}

		return store.Write(func(tx storage.WriteTx) error {
			bp, err := getBillingPeriod(r.Context(), tx, userID, BillingPeriodID(id))
			if err != nil {
				return err
			}

			bp.BudgetPots = append(bp.BudgetPots, BudgetPot{
				CategoryName: form.CategoryName,
				Budget:       form.Amount,
			})

			return updateBillingPeriod(r.Context(), tx, bp)
		})
	}
}

type budgetPotData struct {
	BudgetPot BudgetPot
	Transfers []Transfer
	Today     string
}

func budgetPotHandler(store *storage.Storage) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := web.UserIDFromURLParam(r)
		if err != nil {
			return err
		}

		id, err := web.URLParamAsUUID(r, "billingPeriodID")
		if err != nil {
			return err
		}

		categoryName := chi.URLParam(r, "budgetPotCategory")

		var bp *BillingPeriod
		err = store.Read(func(tx storage.ReadTx) error {
			bp, err = getBillingPeriod(r.Context(), tx, userID, BillingPeriodID(id))
			return err
		})
		if err != nil {
			return err
		}

		now := time.Now()
		data := budgetPotData{
			Today:     now.Format(time.DateOnly),
			Transfers: []Transfer{},
		}

		for _, p := range bp.BudgetPots {
			if p.CategoryName == categoryName {
				data.BudgetPot = p
				break
			}
		}

		for _, t := range bp.Transfers {
			if t.CategoryName == categoryName {
				data.Transfers = append(data.Transfers, t)
			}
		}

		return budgetPotTemplate.Execute(w, data)
	}
}

func deleteBudgetPotHandler(store *storage.Storage) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := web.UserIDFromURLParam(r)
		if err != nil {
			return err
		}

		id, err := web.URLParamAsUUID(r, "billingPeriodID")
		if err != nil {
			return err
		}

		category := chi.URLParam(r, "budgetPotCategory")

		return store.Write(func(tx storage.WriteTx) error {
			bp, err := getBillingPeriod(r.Context(), tx, userID, BillingPeriodID(id))
			if err != nil {
				return err
			}

			bp.BudgetPots = slices.DeleteFunc(bp.BudgetPots, func(b BudgetPot) bool {
				return strings.TrimSpace(b.CategoryName) == category
			})

			return updateBillingPeriod(r.Context(), tx, bp)
		})
	}
}

func createTransferHandler(store *storage.Storage) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := web.UserIDFromURLParam(r)
		if err != nil {
			return err
		}

		id, err := web.URLParamAsUUID(r, "billingPeriodID")
		if err != nil {
			return err
		}

		// TODO: Disable form during sending
		var form transferForm
		if err := web.ParseForm(r, &form); err != nil {
			return err
		}

		return store.Write(func(tx storage.WriteTx) error {
			bp, err := getBillingPeriod(r.Context(), tx, userID, BillingPeriodID(id))
			if err != nil {
				return err
			}

			if err := bp.AddTransfer(form.CategoryName.Value, form.Amount, form.Description,
				time.Time(form.Date)); err != nil {
				return err
			}

			return updateBillingPeriod(r.Context(), tx, bp)
		})
	}
}

func deleteTransferHandler(store *storage.Storage) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := web.UserIDFromURLParam(r)
		if err != nil {
			return err
		}

		bpID, err := web.URLParamAsUUID(r, "billingPeriodID")
		if err != nil {
			return err
		}

		id, err := web.URLParamAsUUID(r, "transferID")
		if err != nil {
			return err
		}

		return store.Write(func(tx storage.WriteTx) error {
			bp, err := getBillingPeriod(r.Context(), tx, userID, BillingPeriodID(bpID))
			if err != nil {
				return err
			}

			bp.Transfers = slices.DeleteFunc(bp.Transfers, func(t Transfer) bool {
				return t.ID == TransferID(id)
			})

			return updateBillingPeriod(r.Context(), tx, bp)
		})
	}
}
