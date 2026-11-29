package httpapi

import (
	"context"
	"fmt"
	"io"
	"time"

	"supermixer/internal/api"
	"supermixer/internal/provision"
	"supermixer/internal/rbac"
	"supermixer/internal/store/db"
)

// A project's database password: the postgres login's, which users connect
// with. Created stacks keep it in their .env apart from the internal roles'
// password (see provision/database_password.go).

// databasePassword checks a database password someone chose, or makes one.
func databasePassword(pw string) (string, error) {
	if pw == "" {
		return provision.GenerateDatabasePassword()
	}
	if err := provision.ValidDatabasePassword(pw); err != nil {
		return "", badRequest("%v", err)
	}
	return pw, nil
}

func (h *handlers) RevealDatabasePassword(ctx context.Context, req api.RevealDatabasePasswordRequestObject) (api.RevealDatabasePasswordResponseObject, error) {
	a, err := h.loadProject(ctx, req.Ref, rbac.ProjectSecretsRead, "see this project's database password")
	if err != nil {
		return nil, err
	}
	p := a.Project()
	conn, err := h.connection(p)
	if err != nil {
		return nil, err
	}
	if conn.Database.Password == "" {
		return nil, conflict("Supermixer has no database password for this project")
	}
	h.audit(ctx, nil, auditEntry{OrgID: &p.OrganizationID, ProjectID: &p.ID, Action: "project.secrets_revealed",
		TargetType: "project", TargetID: p.Ref, TargetName: p.Name, Metadata: map[string]any{"secret": "database_password"}})
	return api.RevealDatabasePassword200JSONResponse{User: conn.Database.User, Password: conn.Database.Password}, nil
}

func (h *handlers) ResetDatabasePassword(ctx context.Context, req api.ResetDatabasePasswordRequestObject) (api.ResetDatabasePasswordResponseObject, error) {
	a, err := h.loadProject(ctx, req.Ref, rbac.ProjectUpdate, "change this project's database password")
	if err != nil {
		return nil, err
	}
	p := a.Project()
	if h.stackOf(p) == nil {
		return nil, conflict("Supermixer connects to this stack: change its database password where it runs, then in this project's connection details")
	}
	if !h.deps.Config.Provisioning.Enabled {
		return nil, errProvisioningOff()
	}
	chosen := deref(req.Body.Password)
	pw, err := databasePassword(chosen)
	if err != nil {
		return nil, err
	}
	status := p.StackStatus.StackStatus
	if status != db.StackStatusRunning && status != db.StackStatusPaused {
		return nil, conflict("the stack must be running or paused to change its database password")
	}
	started := h.runStack(ctx, p, api.StackOperationChangingDatabasePassword, status, func(ctx context.Context, log io.Writer) error {
		return h.resetDatabasePassword(ctx, p, pw, status == db.StackStatusRunning, log)
	})
	if !started {
		return nil, conflict("the stack is busy with another operation; wait for it to finish")
	}
	h.audit(ctx, nil, auditEntry{OrgID: &p.OrganizationID, ProjectID: &p.ID, Action: "project.database_password_reset",
		TargetType: "project", TargetID: p.Ref, TargetName: p.Name, Metadata: map[string]any{"generated": chosen == ""}})
	out, err := h.stackDetail(ctx, p)
	if err != nil {
		return nil, err
	}
	return api.ResetDatabasePassword202JSONResponse(out), nil
}

// resetDatabasePassword writes the new password to the stack's .env and, if
// the stack runs, sets it in the database; then Supermixer's copy, at once:
// Supermixer's own checks with the old one would trip the pooler's block on
// repeated failed logins. Last, the services that sign in as postgres
// (pg-meta, Studio, functions given postgres) are recreated. A paused stack
// gets the password when it starts (ensureDatabase).
func (h *handlers) resetDatabasePassword(ctx context.Context, p db.Project, pw string, running bool, log io.Writer) error {
	started := time.Now() // advice recorded after this may concern the new password
	dir := h.stackLayout(p.Ref).Dir
	if err := provision.PrepareEnv(dir); err != nil { // an older stack's settings first
		return &recoveredError{fmt.Errorf("didn't change the database password: %w", err)}
	}
	env, err := provision.ReadEnv(dir)
	if err != nil {
		return &recoveredError{fmt.Errorf("didn't change the database password: %w", err)}
	}
	conn, err := h.connection(p)
	if err != nil {
		return &recoveredError{fmt.Errorf("didn't change the database password: %w", err)}
	}
	before := provision.DatabasePasswordSettings(env, provision.DatabasePasswordOf(env))
	if err := provision.UpdateEnv(dir, provision.DatabasePasswordSettings(env, pw)); err != nil {
		return &recoveredError{fmt.Errorf("didn't change the database password: %w", err)}
	}
	if running {
		if err := h.ensureDatabase(ctx, p.Ref, log); err != nil {
			fmt.Fprintf(log, "\nsetting the new database password failed (%v); going back to the old one\n", err)
			bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), h.deps.Config.Provisioning.StartTimeout)
			defer cancel()
			if uerr := provision.UpdateEnv(dir, before); uerr != nil {
				return fmt.Errorf("setting the new database password failed (%v), and putting the old one back in .env failed too: %v",
					firstLine(err.Error()), uerr)
			}
			_ = h.ensureDatabase(bctx, p.Ref, log) // in case it got as far as the password
			return &recoveredError{fmt.Errorf("didn't change the database password: %v", firstLine(err.Error()))}
		}
	}
	conn.Database.Password = pw
	if _, err := h.saveConnection(context.WithoutCancel(ctx), p, conn); err != nil {
		return fmt.Errorf("changed the database password, but couldn't save Supermixer's copy: %w", err)
	}
	h.recordRotations(context.WithoutCancel(ctx), p, []string{databasePasswordRotation}, started, log)
	if !running {
		fmt.Fprintf(log, "the stack is paused; it starts with the new database password\n")
		return nil
	}
	if err := h.bringUp(ctx, p.Ref, log); err != nil {
		return fmt.Errorf("changed the database password, but the stack didn't come back up: %w", err)
	}
	return nil
}

// applyDatabaseSetup runs the database setup on every running stack when
// Supermixer starts (before its other background work), so the pooler refuses superusers on stacks that kept
// running through an upgrade of Supermixer (it otherwise runs as a stack
// starts). Nothing is recreated: an older stack's postgres keeps its password.
func (h *handlers) applyDatabaseSetup(ctx context.Context) {
	if !h.deps.Config.Provisioning.Enabled || h.deps.Store == nil {
		return
	}
	rows, err := h.deps.Store.Queries.ListStacksWithStatus(ctx, db.ListStacksWithStatusParams{
		Statuses: []string{string(db.StackStatusRunning)}, Before: time.Now(),
	})
	if err != nil {
		h.deps.Logger.ErrorContext(ctx, "database setup: listing the stacks", "err", err)
		return
	}
	for _, p := range rows {
		if ctx.Err() != nil {
			return
		}
		if !h.stacks.begin(p.Ref, api.StackOperationUpdating) {
			continue // busy: whatever it is ends with a start, or the next one will
		}
		err := provision.PrepareEnv(h.stackLayout(p.Ref).Dir)
		if err == nil {
			// Short: the stack is held (busy) meanwhile, and the other
			// background work waits for this to finish.
			sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err = h.ensureDatabase(sctx, p.Ref, nil)
			cancel()
		}
		h.stacks.end(p.Ref)
		if err != nil {
			h.deps.Logger.WarnContext(ctx, "database setup: a running stack", "project", p.Ref, "err", err)
		}
	}
}
