package moneypenny

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eldelto/core/auth"
	"github.com/eldelto/core/internal/collections"
	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/validate"
	"github.com/eldelto/core/web"
	"github.com/google/uuid"
)

const (
	categoryBucket      = "moneypenny.userCategories"
	billingPeriodBucket = "moneypenny.billingPeriod"
)

var year = time.Hour * 24 * 365

func init() {
	web.RegisterType[EuroCent](`<input id="{{.ID}}" name="{{.ID}}" type="number" step="0.01" value="{{.Value}}" />`)
}

type EuroCent int64

func (ec EuroCent) String() string {
	euro := strconv.Itoa(int(ec) / 100)
	cent := fmt.Sprintf("%02d", int(ec)%100)
	// TODO: Proper localization?
	return euro + "." + cent
}

func (ec *EuroCent) Parse(val string) error {
	normalizedVal := strings.ReplaceAll(val, ",", ".")
	parts := strings.Split(normalizedVal, ".")
	switch len(parts) {
	case 1:
		parts = append(parts, "0")
	case 2:
	default:
		return fmt.Errorf("failed to parse as EuroCent: value=%q", val)
	}

	euro, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return fmt.Errorf("failed to parse as EuroCent: value=%q err=%w", val, err)
	}

	cents, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return fmt.Errorf("failed to parse as EuroCent: value=%q err=%w", val, err)
	}

	*ec = EuroCent((euro * 100) + cents)
	return nil
}

// TODO: Can we actually remove categories?
type Category struct {
	Name string
}

type UserCategories struct {
	UserID     storage.UserID
	Categories []Category
}

func (uc *UserCategories) BucketKey() []byte {
	return uc.UserID[:]
}

func (uc *UserCategories) Validate() error {
	uc.Categories = collections.SetFromSlice(uc.Categories).Slice()
	for _, c := range uc.Categories {
		if err := validate.NotEmpty("category", c); err != nil {
			return err
		}
	}

	return nil
}

type BudgetPot struct {
	CategoryName string
	Budget       EuroCent
}

type TransferID uuid.UUID

func (t TransferID) String() string {
	return uuid.UUID(t).String()
}

type Transfer struct {
	ID           TransferID
	CategoryName string
	Amount       EuroCent
	Description  string
	DateTime     time.Time
}

type BillingPeriodID uuid.UUID

func (b BillingPeriodID) String() string {
	return uuid.UUID(b).String()
}

type BillingPeriod struct {
	ID         BillingPeriodID
	UserID     storage.UserID
	BudgetPots []BudgetPot
	Transfers  []Transfer
	From       time.Time
	Until      time.Time
}

func (bp *BillingPeriod) BucketKey() []byte {
	return bp.ID[:]
}

func validateBudgetPot(field string, p BudgetPot) error {
	return validate.NotEmpty(field+" category name", p.CategoryName)
}

func validateTransfer(field string, t Transfer) error {
	// TODO: Date within billing period
	return errors.Join(
		validate.NotEmpty(field+" category name", t.CategoryName),
		validate.NotEmpty(field+" description", t.Description),
	)
}

func (bp *BillingPeriod) Validate() error {
	return errors.Join(
		validate.NotEqual("from", bp.From, time.Time{}),
		validate.NotEqual("until", bp.Until, time.Time{}),
		validate.True("from, until", bp.From.Before(bp.Until), "from must be before until"),
		validate.Each("budget pot", bp.BudgetPots, validateBudgetPot),
		validate.Each("transfer", bp.Transfers, validateTransfer),
	)
}

func (bp *BillingPeriod) AddTransfer(category string, amount EuroCent, description string,
	date time.Time) error {
	id, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("add transfer: %w", err)
	}

	t := Transfer{
		ID:           TransferID(id),
		CategoryName: category,
		Amount:       amount,
		Description:  description,
		DateTime:     date,
	}
	bp.Transfers = append(bp.Transfers, t)

	return nil
}

func Initialize(store *storage.Storage) {
	store.RegisterBucket(storage.Bucket{
		Name:          categoryBucket,
		Retention:     1 * year,
		KeepRevisions: 1,
		PreCommitFuncs: []storage.PreCommitFunc{
			validate.BeforeCommit(&UserCategories{}),
		},
	})
	store.RegisterBucket(storage.Bucket{
		Name:          billingPeriodBucket,
		Retention:     1 * year,
		KeepRevisions: 1,
		PreCommitFuncs: []storage.PreCommitFunc{
			validate.BeforeCommit(&BillingPeriod{}),
		},
		PostCommitFuncs: []storage.PostCommitFunc{storage.CDC},
	})
}

func categoryResource(userID storage.UserID, parts ...string) auth.Resource {
	parts = append([]string{"/user", userID.String(), "category"}, parts...)

	r, err := auth.NewResource(parts...)
	if err != nil {
		panic(err)
	}

	return r
}

func listCategories(ctx context.Context, tx storage.ReadTx, userID storage.UserID) ([]Category, error) {
	cap, err := auth.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	if err := cap.RequireRead(categoryResource(userID)); err != nil {
		return nil, err
	}

	user, err := cap.RequireUser()
	if err != nil {
		return nil, err
	}

	userCategories, err := storage.Load[*UserCategories](tx, categoryBucket, user.ID[:])
	switch {
	case errors.Is(err, storage.ErrNotFound):
		return []Category{}, nil
	case err != nil:
		return nil, err
	}

	slices.SortFunc(userCategories.Categories, func(a, b Category) int {
		return strings.Compare(a.Name, b.Name)
	})
	return userCategories.Categories, nil
}

func createCategory(ctx context.Context, tx storage.WriteTx, userID storage.UserID, name string) error {
	cap, err := auth.FromContext(ctx)
	if err != nil {
		return err
	}

	if err := cap.RequireWrite(categoryResource(userID)); err != nil {
		return err
	}

	user, err := cap.RequireUser()
	if err != nil {
		return err
	}

	category := Category{name}
	categories, err := listCategories(ctx, tx, userID)
	if err != nil {
		return err
	}

	categories = append(categories, category)
	userCategories := UserCategories{
		UserID:     user.ID,
		Categories: categories,
	}

	return storage.Store(tx, categoryBucket, &userCategories, user.ID)
}

func deleteCategory(ctx context.Context, tx storage.WriteTx, userID storage.UserID,
	name string) error {
	cap, err := auth.FromContext(ctx)
	if err != nil {
		return err
	}

	if err := cap.RequireWrite(categoryResource(userID, name)); err != nil {
		return err
	}

	user, err := cap.RequireUser()
	if err != nil {
		return err
	}

	categories, err := listCategories(ctx, tx, userID)
	if err != nil {
		return err
	}
	categories = slices.DeleteFunc(categories, func(c Category) bool {
		return c.Name == name
	})

	userCategories := UserCategories{
		UserID:     user.ID,
		Categories: categories,
	}

	return storage.Store(tx, categoryBucket, &userCategories, user.ID)
}

func billingPeriodResource(userID storage.UserID, parts ...string) auth.Resource {
	parts = append([]string{"/user", userID.String(), "billingPeriod"}, parts...)

	r, err := auth.NewResource(parts...)
	if err != nil {
		panic(err)
	}

	return r
}

func listBillingPeriods(ctx context.Context, tx storage.ReadTx,
	userID storage.UserID) ([]*BillingPeriod, error) {
	cap, err := auth.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	if err := cap.RequireRead(billingPeriodResource(userID)); err != nil {
		return nil, err
	}

	bps, err := storage.ListFunc[*BillingPeriod](tx, billingPeriodBucket, func(bp *BillingPeriod) bool {
		return bp.UserID == userID
	})

	return bps, err
}

func getBillingPeriod(ctx context.Context, tx storage.ReadTx,
	userID storage.UserID, id BillingPeriodID) (*BillingPeriod, error) {
	cap, err := auth.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	if err := cap.RequireRead(billingPeriodResource(userID)); err != nil {
		return nil, err
	}

	return storage.Load[*BillingPeriod](tx, billingPeriodBucket, id[:])
}

func currentBillingPeriod(ctx context.Context, tx storage.ReadTx,
	userID storage.UserID) (*BillingPeriod, error) {
	cap, err := auth.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	if err := cap.RequireRead(billingPeriodResource(userID)); err != nil {
		return nil, err
	}

	now := time.Now()
	bp, err := storage.LoadFunc[*BillingPeriod](tx, billingPeriodBucket, func(bp *BillingPeriod) bool {
		return now.After(bp.From) && now.Before(bp.Until)
	})

	return bp, err
}

// TODO: Move to settings
const cutoffDay = 15

func createFrom(t time.Time) time.Time {
	month := t.Month()
	if t.Day() < cutoffDay {
		month--
	}

	return time.Date(t.Year(), month, cutoffDay, 0, 0, 0, 0, time.UTC)
}

func createUntil(t time.Time) time.Time {
	month := t.Month()
	if t.Day() < cutoffDay {
		month--
	}

	return time.Date(t.Year(), month+1, cutoffDay, 0, 0, 0, -1, time.UTC)
}

func createNextBillingPeriod(ctx context.Context, tx storage.WriteTx,
	userID storage.UserID) (*BillingPeriod, error) {
	cap, err := auth.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	if err := cap.RequireWrite(billingPeriodResource(userID)); err != nil {
		return nil, err
	}

	user, err := cap.RequireUser()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	lastMonth := now.AddDate(0, -1, 0)
	lastBP, err := storage.LoadFunc[*BillingPeriod](tx, billingPeriodBucket, func(bp *BillingPeriod) bool {
		return lastMonth.After(bp.From) && lastMonth.Before(bp.Until)
	})
	switch {
	case errors.Is(err, storage.ErrNotFound):
	case err != nil:
		return nil, fmt.Errorf("create next billing period: %w", err)
	}

	budgePots := []BudgetPot{}
	if lastBP != nil {
		budgePots = lastBP.BudgetPots
	}

	id, err := uuid.NewRandom()
	if err != nil {
		return nil, fmt.Errorf("create next billing period: %w", err)
	}

	from := createFrom(now)
	until := createUntil(now)
	bp := BillingPeriod{
		ID:         BillingPeriodID(id),
		UserID:     userID,
		From:       from,
		Until:      until,
		Transfers:  []Transfer{},
		BudgetPots: budgePots,
	}

	if err := storage.Store(tx, billingPeriodBucket, &bp, user.ID); err != nil {
		return nil, fmt.Errorf("create next billing period: %w", err)
	}

	return &bp, err
}

func updateBillingPeriod(ctx context.Context, tx storage.WriteTx, bp *BillingPeriod) error {
	cap, err := auth.FromContext(ctx)
	if err != nil {
		return err
	}

	if err := cap.RequireWrite(billingPeriodResource(bp.UserID, bp.ID.String())); err != nil {
		return err
	}

	user, err := cap.RequireUser()
	if err != nil {
		return err
	}

	if err := storage.Store(tx, billingPeriodBucket, bp, user.ID); err != nil {
		return fmt.Errorf("update billing period: %w", err)
	}

	return err
}

// Category
// - deletedAt

// BillingPeriod
// - start
// - end
