package moneypenny

import (
	"bytes"
	"errors"
	"net/http"
	"slices"

	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/web"
	"github.com/go-chi/chi/v5"
	"github.com/starfederation/datastar-go/datastar"
)

var (
	billingPeriodTemplate  = templater.GetP("billingPeriod.html")
	billingPeriodsTemplate = templater.GetP("billingPeriods.html")
)

func NewBillingPeriodController(store *storage.Storage) chi.Router {
	r := chi.NewRouter()
	r.Get("/", errorHandlers.Handle(listBillingPeriodsHandler(store)))
	r.Get("/{billingPeriodID}", errorHandlers.Handle(getBillingPeriodHandler(store)))
	r.Get("/{billingPeriodID}/sse", errorHandlers.Handle(getBillingPeriodSSEHandler(store)))
	r.Get("/current", errorHandlers.Handle(currentBillingPeriodHandler(store)))

	r.Post("/{billingPeriodID}/budgetPot",
		errorHandlers.Handle(createBudgetPotHandler(store)))
	// r.Put("/{periodID}/budgetPot/{budgetPotID}",
	//errorHandlers.Handle(updateBudgetPotHandler(service)))
	r.Delete("/{billingPeriodID}/budgetPot/{budgetPotCategory}",
		errorHandlers.Handle(deleteBudgetPotHandler(store)))

	// r.Post("/{periodID}/transfer", errorHandlers.Handle(createTransferHandler(service)))
	// r.Delete("/{periodID}/transfer/{transferID}", errorHandlers.Handle(deleteTransferHandler(service)))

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

		return billingPeriodTemplate.Execute(w, bp)
	}
}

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

		sse := datastar.NewSSE(w, r)

		// TODO:
		// - Multiple types
		// - Brotli compression
		// - Check permissions continuously
		// - Skip initial state push if nothing changed
		// - Replace data
		return storage.OnChange[*BillingPeriod](r.Context(), bp,
			func(state, bp *BillingPeriod) (*BillingPeriod, error) {
				buf := bytes.Buffer{}
				if err := billingPeriodTemplate.Execute(&buf, bp); err != nil {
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

type createBudgetCategoryForm struct {
	CategoryName string   `json:"categoryName"`
	Amount       EuroCent `json:"amount"`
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

		var form createBudgetCategoryForm
		if err := datastar.ReadSignals(r, &form); err != nil {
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
				return b.CategoryName == category
			})

			return updateBillingPeriod(r.Context(), tx, bp)
		})
	}
}
