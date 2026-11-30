package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"supermixer/internal/api"
	"supermixer/internal/config"
	"supermixer/internal/naming"
	"supermixer/internal/provision"
	"supermixer/internal/rbac"
	"supermixer/internal/stack"
	"supermixer/internal/store/db"
)

// Stacks Supermixer created itself (Stage 4): one background operation per
// stack at a time, its docker compose output appended to supermixer.log in the stack's
// folder, and its status saved when the operation ends.

const stackLogName = "supermixer.log"

type stackJobs struct {
	mu  sync.Mutex
	ops map[string]api.StackOperation // ref → what's running
	wg  sync.WaitGroup
}

func (j *stackJobs) begin(ref string, op api.StackOperation) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.ops == nil {
		j.ops = map[string]api.StackOperation{}
	}
	if _, busy := j.ops[ref]; busy {
		return false
	}
	j.ops[ref] = op
	j.wg.Add(1)
	return true
}

func (j *stackJobs) end(ref string) {
	j.mu.Lock()
	delete(j.ops, ref)
	j.mu.Unlock()
	j.wg.Done()
}

func (j *stackJobs) current(ref string) *api.StackOperation {
	j.mu.Lock()
	defer j.mu.Unlock()
	if op, ok := j.ops[ref]; ok {
		return &op
	}
	return nil
}

// Wait blocks until running operations end (tests, shutdown).
func (j *stackJobs) Wait() { j.wg.Wait() }

func (h *handlers) stackLayout(ref string) provision.Layout {
	return provision.Layout{Dir: filepath.Join(h.deps.Config.Provisioning.StacksDir, ref), Project: "supermixer-" + ref}
}

func (h *handlers) compose(ref string) provision.Compose {
	return provision.Compose{Docker: h.deps.Config.Provisioning.Docker, Layout: h.stackLayout(ref)}
}

func errProvisioningOff() error {
	return newError(http.StatusConflict, "this Supermixer server doesn't create stacks: set provisioning.enabled in its configuration")
}

// stackOf is a project's stack summary, nil for connected projects.
func (h *handlers) stackOf(p db.Project) *api.Stack {
	if !p.Managed || !p.StackStatus.Valid {
		return nil
	}
	s := &api.Stack{
		Status: api.StackStatus(p.StackStatus.StackStatus), Error: p.StackError, StatusAt: p.StackStatusAt,
		Template: p.StackTemplate, Operation: h.stacks.current(p.Ref),
	}
	s.Studio, s.Logs = h.stackFeatures(p.Ref)
	s.Tls = h.stackTLS(p.Ref)
	return s
}

// stackFeatures reports whether a stack runs Supabase Studio and collects
// logs, as its .env records them. Stacks from before these settings have
// no entries, and do both.
func (h *handlers) stackFeatures(ref string) (studio, logs bool) {
	env, err := provision.ReadEnv(h.stackLayout(ref).Dir)
	if err != nil {
		return true, true
	}
	v, ok := env[provision.StudioEnv]
	return !ok || v == "true", provision.LogsOf(env)
}

func (h *handlers) CreateStack(ctx context.Context, req api.CreateStackRequestObject) (api.CreateStackResponseObject, error) {
	// Access first, so an outsider learns nothing, not even this setting.
	a, err := h.loadOrg(ctx, req.Slug, rbac.ProjectsCreate, "add projects")
	if err != nil {
		return nil, err
	}
	if !h.deps.Config.Provisioning.Enabled {
		return nil, errProvisioningOff()
	}
	out, err := h.createStack(ctx, a, req.Body.Name, deref(req.Body.DatabasePassword), nil, nil)
	if err != nil {
		return nil, err
	}
	return api.CreateStack202JSONResponse(out), nil
}

// createStack creates a project and starts its stack in the background.
// dbPassword is the postgres login's password; empty, one is generated.
// stage, if given, adds files to the stack's folder before it's committed
// (a backup to restore, which upStack then replays).
func (h *handlers) createStack(ctx context.Context, a *orgAccess, rawName, dbPassword string, auditMeta map[string]any,
	stage func(dir string) error) (api.Project, error) {
	pv := h.deps.Config.Provisioning
	name, err := validProjectName(rawName)
	if err != nil {
		return api.Project{}, err
	}
	if dbPassword, err = databasePassword(dbPassword); err != nil {
		return api.Project{}, err
	}
	ports, err := h.allocatePorts(ctx, pv)
	if err != nil {
		return api.Project{}, err
	}
	if err := checkNetworkRoom(ctx, pv.Docker); err != nil {
		return api.Project{}, err
	}
	// With a certificate, new stacks use TLS from the start. If they can't
	// yet (no certificate for public_host, or Compose too old), they start
	// without, and can turn it on later; unless browsers would refuse a
	// plain stack there (HSTS).
	tlsOn, tlsSkipped := h.deps.TLS.Enabled(), ""
	if err := h.checkStackTLS(ctx, tlsOn); err != nil {
		if h.hstsPinsStacks() {
			return api.Project{}, err
		}
		tlsOn, tlsSkipped = false, err.Error()
		h.deps.Logger.WarnContext(ctx, "creating a stack without TLS", "reason", tlsSkipped)
	}
	now := time.Now()
	secrets, err := provision.GenerateSecrets(now)
	if err != nil {
		return api.Project{}, err
	}
	apiKeys, err := provision.GenerateAPIKeys(secrets.JWTSecret, now)
	if err != nil {
		return api.Project{}, err
	}

	var project db.Project
	var layout provision.Layout
	written := false
	err = h.deps.Store.InTx(ctx, func(q *db.Queries) error {
		ref, err := uniqueRef(ctx, q)
		if err != nil {
			return err
		}
		conn := managedConnection(pv, ref, ports, dbPassword, secrets, apiKeys, tlsOn)
		sealed, err := h.seal(ref, conn)
		if err != nil {
			return err
		}
		if err := checkProjectLimit(ctx, q, a.Org.ID, a.Org.Name); err != nil {
			return err
		}
		created, err := q.CreateProject(ctx, db.CreateProjectParams{
			Ref: ref, OrganizationID: a.Org.ID, Name: name, ApiUrl: conn.APIURL, StudioUrl: publicURL(pv, ports.API, tlsOn),
			DbHost: conn.Database.Host, DbPort: int32(conn.Database.Port), DbName: conn.Database.Name,
			DbUser: conn.Database.User, DbSslmode: conn.Database.SSLMode, Secrets: sealed, CreatedBy: &a.User.User.ID,
		})
		if err != nil {
			return err
		}
		project, err = q.SetProjectStack(ctx, db.SetProjectStackParams{
			ID: created.ID, StackStatus: db.NullStackStatus{StackStatus: db.StackStatusProvisioning, Valid: true},
			StackTemplate: provision.TemplateVersion(),
			StackApiPort:  i32(ports.API), StackDbPort: i32(ports.DB), StackPoolerPort: i32(ports.Pooler),
		})
		if err != nil {
			return err
		}
		meta := map[string]any{"api_url": project.ApiUrl, "managed": true, "template": project.StackTemplate, "tls": tlsOn}
		if tlsSkipped != "" {
			meta["tls_skipped"] = tlsSkipped
		}
		for k, v := range auditMeta {
			meta[k] = v
		}
		h.audit(ctx, q, auditEntry{OrgID: &a.Org.ID, ProjectID: &project.ID, Action: "project.created", TargetType: "project",
			TargetID: project.Ref, TargetName: project.Name, Metadata: meta})

		// The files are written before the row is committed, so a stack
		// never exists without them ("Try again" only needs compose up).
		env := secrets.Env()
		for k, v := range apiKeys.Env() {
			env[k] = v
		}
		for k, v := range stackEnv(pv, ref, ports, tlsOn) {
			env[k] = v
		}
		maps.Copy(env, provision.DatabasePasswordSettings(env, dbPassword))
		layout = h.stackLayout(ref)
		if err := provision.WriteStack(layout, env); err != nil {
			return newError(http.StatusInternalServerError, "writing the stack's files: %v", err)
		}
		written = true
		if stage != nil {
			if err := stage(layout.Dir); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && written {
		_ = os.RemoveAll(layout.Dir) // nothing has run from it yet
	}
	if isUniqueViolation(err) {
		return api.Project{}, conflict("another stack took one of those ports at the same moment; try again")
	}
	if err != nil {
		return api.Project{}, err
	}

	h.hsts.forget()
	timeout := h.deps.Config.Provisioning.StartTimeout
	if stage != nil {
		timeout = h.restoreTimeout()
	}
	h.runStackFor(ctx, project, api.StackOperationStarting, db.StackStatusRunning, timeout, h.upStack(project.Ref))
	return h.toProject(project, a.Org.Slug, a.Org.Name, rbac.EffectiveProjectRole(a.Role, nil))
}

func uniqueRef(ctx context.Context, q *db.Queries) (string, error) {
	for {
		ref, err := naming.ProjectRef()
		if err != nil {
			return "", err
		}
		exists, err := q.ProjectRefExists(ctx, ref)
		if err != nil {
			return "", err
		}
		if !exists {
			return ref, nil
		}
	}
}

func i32(n int) *int32 {
	v := int32(n)
	return &v
}

// publicURL is a created stack's API address, as users reach it.
func publicURL(pv config.Provisioning, port int, tls bool) string {
	if tls {
		return "https://" + hostPort(pv.PublicHost, port)
	}
	return "http://" + hostPort(pv.PublicHost, port)
}

// stackSSLMode is how clients connect to a created stack's Postgres ports:
// checking the certificate with TLS, and in plain text without (the
// pooler doesn't offer TLS then).
func stackSSLMode(tls bool) string {
	if tls {
		return "verify-full"
	}
	return "disable"
}

func hostPort(host string, port int) string {
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]" // IPv6
	}
	return host + ":" + strconv.Itoa(port)
}

// stackEnv is the .env settings Supermixer chooses for a stack, on top of
// its generated secrets.
func stackEnv(pv config.Provisioning, ref string, p provision.Ports, tls bool) map[string]string {
	public := publicURL(pv, p.API, tls)
	return map[string]string{
		provision.StudioEnv:             strconv.FormatBool(pv.Studio),
		provision.LogsEnv:               strconv.FormatBool(pv.Logs),
		provision.TLSEnv:                strconv.FormatBool(tls),
		"API_GW_HTTP_PORT":              strconv.Itoa(p.API),
		"KONG_HTTP_PORT":                strconv.Itoa(p.API),
		"POSTGRES_PORT":                 strconv.Itoa(p.DB),
		"POOLER_PROXY_PORT_TRANSACTION": strconv.Itoa(p.Pooler),
		"POOLER_TENANT_ID":              ref,
		"SUPABASE_PUBLIC_URL":           public,
		"API_EXTERNAL_URL":              public + "/auth/v1",
		// Not the example's fake SMTP login: none until one is set (Emails).
		"SMTP_USER": "",
		"SMTP_PASS": "",
	}
}

// managedConnection is a stack Supermixer created, at the addresses users
// reach it at (Supermixer itself may dial connect_host: see StackNetwork).
// dbPassword is the postgres login's (not POSTGRES_PASSWORD: see
// provision/database_password.go).
func managedConnection(pv config.Provisioning, ref string, p provision.Ports, dbPassword string, s provision.Secrets, k provision.APIKeys, tls bool) stack.Connection {
	return stack.Connection{
		APIURL: publicURL(pv, p.API, tls),
		Database: stack.Database{
			Host: strings.Trim(pv.PublicHost, "[]"), Port: p.DB, Name: "postgres", User: "postgres." + ref,
			Password: dbPassword, SSLMode: stackSSLMode(tls),
		},
		Keys: stack.Keys{
			Anon: s.AnonKey, ServiceRole: s.ServiceRoleKey, JWTSecret: s.JWTSecret,
			Publishable: k.Publishable, Secret: k.Secret,
		},
	}
}

// allocatePorts picks free ports: not held by another stack in the database,
// not published by any running container, and (best effort) not listened on.
// checkNetworkRoom refuses a new stack, before anything is created, when
// Docker has no room for its network (see provision.ErrNoNetworkRoom).
func checkNetworkRoom(ctx context.Context, docker string) error {
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := provision.CheckNetworkRoom(dctx, docker)
	if errors.Is(err, provision.ErrNoNetworkRoom) {
		return &apiError{status: http.StatusServiceUnavailable, code: "docker_networks_full",
			message: "This server has no room for another stack: " + provision.ErrNoNetworkRoom.Error()}
	} else if err != nil {
		return newError(http.StatusBadGateway, "can't reach Docker: %v", err)
	}
	return nil
}

func (h *handlers) allocatePorts(ctx context.Context, pv config.Provisioning) (provision.Ports, error) {
	ranges := make([]provision.PortRange, 3)
	for i, raw := range []string{pv.APIPorts, pv.DBPorts, pv.PoolerPorts} {
		r, err := config.ParsePortRange(raw)
		if err != nil {
			return provision.Ports{}, err
		}
		ranges[i] = provision.PortRange{First: r.First, Last: r.Last}
	}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	taken, err := provision.PublishedPorts(dctx, pv.Docker)
	if err != nil {
		return provision.Ports{}, newError(http.StatusBadGateway, "can't reach Docker: %v", err)
	}
	rows, err := h.deps.Store.Queries.ListStackPorts(ctx)
	if err != nil {
		return provision.Ports{}, err
	}
	for _, r := range rows {
		for _, p := range []*int32{r.StackApiPort, r.StackDbPort, r.StackPoolerPort} {
			if p != nil {
				taken[int(*p)] = true
			}
		}
	}
	free := h.deps.PortFree
	if free == nil {
		free = provision.ListenFree
	}
	ports, err := provision.AllocatePorts(ranges[0], ranges[1], ranges[2], taken, free)
	if errors.Is(err, provision.ErrNoPorts) {
		return provision.Ports{}, newError(http.StatusConflict, "%v; widen the provisioning port ranges", err)
	}
	return ports, err
}

// While an operation runs it touches the stack's status time every
// stackHeartbeat; a provisioning or deleting stack untouched for stackStale
// was cut short (its server stopped), and is marked failed.
const (
	stackHeartbeat = 30 * time.Second
	stackStale     = 3 * time.Minute
)

// upStack starts a stack. It also finishes what a restore left: an in-place
// restore that was interrupted goes back to the previous database, and a
// project created from a backup restores it (again, if it failed before).
func (h *handlers) upStack(ref string) func(ctx context.Context, log io.Writer) error {
	return func(ctx context.Context, log io.Writer) error {
		dir := h.stackLayout(ref).Dir
		env, err := provision.ReadEnv(dir)
		if err != nil {
			return err
		}
		var undone *recoveredError
		if prev := env[provision.RestoringFrom]; prev != "" {
			fresh := provision.DataVolume(env)
			fmt.Fprintf(log, "\na restore didn't finish; going back to the previous database (%s)\n", prev)
			if err := provision.UpdateEnv(dir, map[string]string{"DB_DATA_VOLUME": prev, provision.RestoringFrom: ""}); err != nil {
				return err
			}
			defer func() {
				if fresh != prev {
					if err := h.compose(ref).RemoveVolume(context.WithoutCancel(ctx), log, fresh); err != nil {
						fmt.Fprintf(log, "\nthe unfinished restore's volume is left over: %v\n", err)
					}
				}
			}()
			undone = &recoveredError{errors.New("a restore didn't finish, so the project is back on the database it had before")}
		}
		if err := h.bringUp(ctx, ref, log); err != nil {
			return err
		}
		// An upgrade Supermixer stopped during: the files are the new
		// version's, and now they run, so finish it.
		if provision.UpgradeInterrupted(dir) {
			row, err := h.deps.Store.Queries.GetProjectByRef(ctx, ref)
			if err != nil {
				return err
			}
			if err := h.finishUpgrade(ctx, row.Project, log); err != nil {
				return fmt.Errorf("finishing an interrupted upgrade: %w", err)
			}
		}
		if pending := provision.PendingRestore(dir); dirExists(pending) {
			if err := h.restorePending(ctx, ref, pending, log); err != nil {
				return fmt.Errorf("restoring the backup this project was created from: %w", err)
			}
		}
		if undone != nil {
			return undone
		}
		return nil
	}
}

// bringUp starts the stack's files as they are.
func (h *handlers) bringUp(ctx context.Context, ref string, log io.Writer) error {
	dir := h.stackLayout(ref).Dir
	studio := h.deps.Config.Provisioning.Studio
	if !studio {
		if err := h.checkCompose(ctx); err != nil {
			return err
		}
	}
	if err := h.prepareStackTLS(ctx, ref, log); err != nil {
		return err
	}
	if err := provision.UpdateEnv(dir, map[string]string{provision.StudioEnv: strconv.FormatBool(studio)}); err != nil {
		return fmt.Errorf("updating the stack's files: %w", err)
	}
	if err := provision.PrepareStack(dir); err != nil {
		return fmt.Errorf("updating the stack's files: %w", err)
	}
	c := h.compose(ref)
	if err := c.Up(ctx, log); err != nil {
		return err
	}
	// up leaves a Studio container of a stack that ran it running: it's left
	// out now, not an orphan.
	if !studio {
		if err := c.RemoveStudio(ctx, log); err != nil {
			return fmt.Errorf("removing Supabase Studio: %w", err)
		}
	}
	return h.ensureDatabase(ctx, ref, log)
}

// checkCompose refuses a Docker Compose too old for stacks without Studio,
// whose overlay needs !reset. A version it can't read isn't refused: the
// compose command itself then says what's wrong.
func (h *handlers) checkCompose(ctx context.Context) error {
	if h.composeOK.Load() {
		return nil
	}
	v, err := provision.ComposeVersion(ctx, h.deps.Config.Provisioning.Docker)
	if err != nil {
		return nil
	}
	if !provision.ComposeAtLeast(v, provision.MinCompose) {
		return fmt.Errorf("docker compose %s is too old: stacks without Supabase Studio need %s or later. Upgrade Docker Compose, or set studio = true under [provisioning]", v, provision.MinCompose)
	}
	h.composeOK.Store(true)
	return nil
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// ensureDatabase sets up the logins in the stack's database (see
// provision.EnsureDatabase), after every start.
func (h *handlers) ensureDatabase(ctx context.Context, ref string, log io.Writer) error {
	env, err := provision.ReadEnv(h.stackLayout(ref).Dir)
	if err != nil {
		return err
	}
	if err := h.compose(ref).EnsureDatabase(ctx, log, env); err != nil {
		return fmt.Errorf("setting up the stack's database logins: %w", err)
	}
	return nil
}

// runStack runs fn in the background as op, then saves the stack's status:
// ok on success, failed (with the error) otherwise. The job keeps reqCtx's
// values (who asked, from where, for audit entries) but not its deadline.
func (h *handlers) runStack(reqCtx context.Context, p db.Project, op api.StackOperation, ok db.StackStatus, fn func(ctx context.Context, log io.Writer) error) bool {
	return h.runStackFor(reqCtx, p, op, ok, h.deps.Config.Provisioning.StartTimeout, fn)
}

// restoreTimeout bounds a restore: a backup, a start, the replay and a restart.
func (h *handlers) restoreTimeout() time.Duration { return 2 * h.deps.Config.Provisioning.StartTimeout }

// runStackFor is runStack with a time limit of its own.
func (h *handlers) runStackFor(reqCtx context.Context, p db.Project, op api.StackOperation, ok db.StackStatus, timeout time.Duration, fn func(ctx context.Context, log io.Writer) error) bool {
	if !h.stacks.begin(p.Ref, op) {
		return false
	}
	h.runStackHeld(reqCtx, p, op, ok, timeout, fn)
	return true
}

// runStackHeld is runStackFor for a caller that has already begun op on
// the stack (stacks.begin); the job ends it.
func (h *handlers) runStackHeld(reqCtx context.Context, p db.Project, op api.StackOperation, ok db.StackStatus, timeout time.Duration, fn func(ctx context.Context, log io.Writer) error) {
	go func() {
		defer h.stacks.end(p.Ref)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(reqCtx), timeout)
		defer cancel()
		// The heartbeat lasts as long as the job, past its time limit too
		// (undoing a restore that ran out of time still needs a while).
		beat, stopBeat := context.WithCancel(context.WithoutCancel(reqCtx))
		defer stopBeat()
		go func() {
			t := time.NewTicker(stackHeartbeat)
			defer t.Stop()
			for {
				select {
				case <-beat.Done():
					return
				case <-t.C:
					_ = h.deps.Store.Queries.TouchStack(beat, p.ID)
				}
			}
		}()
		log := &stackLog{dir: h.stackLayout(p.Ref).Dir}
		defer log.Close()
		fmt.Fprintf(log, "\n== %s: %s ==\n", time.Now().UTC().Format(time.RFC3339), op)
		err := fn(ctx, log)
		status, msg := ok, ""
		var recovered *recoveredError
		if errors.As(err, &recovered) {
			msg = recovered.Error() // the stack is fine; say what didn't happen
			fmt.Fprintf(log, "\n%s didn't complete: %v\n", op, err)
			h.deps.Logger.Warn("stack operation recovered", "ref", p.Ref, "operation", op, "err", err)
		} else if err != nil {
			status, msg = db.StackStatusFailed, err.Error()
			fmt.Fprintf(log, "\n%s failed: %v\n", op, err)
			h.deps.Logger.Warn("stack operation failed", "ref", p.Ref, "operation", op, "err", err)
		} else {
			fmt.Fprintf(log, "\n%s done\n", op)
		}
		stopBeat()
		h.health.forget(p.Ref)
		if err != nil {
			// In the audit log, so webhooks and chat channels hear of it.
			meta := map[string]any{"operation": string(op), "error": firstLine(msg)}
			if recovered != nil {
				meta["recovered"] = true
			}
			h.audit(context.WithoutCancel(reqCtx), nil, auditEntry{OrgID: &p.OrganizationID, ProjectID: &p.ID,
				Action: "project.operation_failed", TargetType: "project", TargetID: p.Ref, TargetName: p.Name, Metadata: meta})
		}
		if op == api.StackOperationDeleting && err == nil {
			return // the project row is gone
		}
		if _, err := h.deps.Store.Queries.SetStackStatus(context.Background(), db.SetStackStatusParams{
			ID: p.ID, StackStatus: db.NullStackStatus{StackStatus: status, Valid: true}, StackError: msg,
		}); err != nil {
			h.deps.Logger.Error("saving stack status", "ref", p.Ref, "err", err)
		}
	}()
}

// recoverRestores finds running stacks a restore in place left on a new
// database (Supermixer stopped during it) and puts them back on the old one,
// and stacks an upgrade stopped partway, which it brings up on the new version.
func (h *handlers) recoverRestores(ctx context.Context, before time.Time) {
	if !h.deps.Config.Provisioning.Enabled {
		return
	}
	rows, err := h.deps.Store.Queries.ListStacksWithStatus(ctx, db.ListStacksWithStatusParams{
		Statuses: []string{string(db.StackStatusRunning)}, Before: before,
	})
	if err != nil {
		h.deps.Logger.Error("checking interrupted restores", "err", err)
		return
	}
	for _, p := range rows {
		if h.stacks.current(p.Ref) != nil {
			continue
		}
		dir := h.stackLayout(p.Ref).Dir
		env, err := provision.ReadEnv(dir)
		if err != nil || (env[provision.RestoringFrom] == "" && !provision.UpgradeInterrupted(dir)) {
			continue
		}
		h.deps.Logger.Warn("finishing an interrupted restore or upgrade", "ref", p.Ref)
		start := h.upStack(p.Ref)
		op := api.StackOperationRestoring
		if env[provision.RestoringFrom] == "" {
			op = api.StackOperationUpgrading
		}
		h.runStack(ctx, p, op, db.StackStatusRunning, func(ctx context.Context, log io.Writer) error {
			if err := h.compose(p.Ref).Stop(ctx, log); err != nil {
				return err
			}
			return start(ctx, log)
		})
	}
}

// recoveredError is an operation that failed but left the stack as it was
// (a restore that went back to the previous database): its status stays.
type recoveredError struct{ err error }

func (e *recoveredError) Error() string { return e.err.Error() }
func (e *recoveredError) Unwrap() error { return e.err }

// stackLog appends to the stack's supermixer.log once its folder exists.
type stackLog struct {
	dir string
	f   *os.File
}

func (l *stackLog) Write(p []byte) (int, error) {
	if l.f == nil {
		if _, err := os.Stat(l.dir); err != nil {
			return len(p), nil // not written yet (or already removed)
		}
		f, err := os.OpenFile(filepath.Join(l.dir, stackLogName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return len(p), nil
		}
		l.f = f
	}
	return l.f.Write(p)
}

func (l *stackLog) Close() {
	if l.f != nil {
		_ = l.f.Close()
	}
}

// watchStacks recovers stacks at startup and then every minute until ctx ends.
func (h *handlers) watchStacks(ctx context.Context) {
	h.recoverStacks(ctx, time.Now().Add(-stackStale))
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.recoverStacks(ctx, time.Now().Add(-stackStale))
		}
	}
}

// recoverStacks fails operations that stopped without finishing: creating or
// deleting stacks whose status hasn't been touched since before (a running
// operation, on this server or another, touches it every stackHeartbeat).
// They can then be started (or deleted) again.
func (h *handlers) recoverStacks(ctx context.Context, before time.Time) {
	h.recoverRestores(ctx, before)
	rows, err := h.deps.Store.Queries.ListStacksWithStatus(ctx, db.ListStacksWithStatusParams{
		Statuses: []string{string(db.StackStatusProvisioning), string(db.StackStatusDeleting)}, Before: before,
	})
	if err != nil {
		h.deps.Logger.Error("checking interrupted stacks", "err", err)
		return
	}
	for _, p := range rows {
		if h.stacks.current(p.Ref) != nil {
			continue // ours, and still running
		}
		msg := "Supermixer stopped while the stack was being created; start it again, or delete it"
		if p.StackStatus.StackStatus == db.StackStatusDeleting {
			msg = "Supermixer stopped while the stack was being deleted; delete it again"
		}
		if _, err := h.deps.Store.Queries.SetStackStatus(ctx, db.SetStackStatusParams{
			ID: p.ID, StackStatus: db.NullStackStatus{StackStatus: db.StackStatusFailed, Valid: true}, StackError: msg,
		}); err != nil {
			h.deps.Logger.Error("marking an interrupted stack failed", "ref", p.Ref, "err", err)
		}
	}
}

func (h *handlers) GetStack(ctx context.Context, req api.GetStackRequestObject) (api.GetStackResponseObject, error) {
	// An operation that ends between reading the row and reading the
	// operation would show the old status with no operation; read again.
	running := h.stacks.current(req.Ref) != nil
	a, err := h.loadProject(ctx, req.Ref, rbac.ProjectRead, "view this project")
	if err != nil {
		return nil, err
	}
	if running && h.stacks.current(req.Ref) == nil {
		if a, err = h.loadProject(ctx, req.Ref, rbac.ProjectRead, "view this project"); err != nil {
			return nil, err
		}
	}
	out, err := h.stackDetail(ctx, a.Project())
	if err != nil {
		return nil, err
	}
	return api.GetStack200JSONResponse(out), nil
}

func (h *handlers) stackDetail(ctx context.Context, p db.Project) (api.StackDetail, error) {
	s := h.stackOf(p)
	if s == nil {
		return api.StackDetail{}, newError(http.StatusNotFound, "this project is a stack Supermixer connects to, not one it created")
	}
	out := api.StackDetail{Status: s.Status, Error: s.Error, StatusAt: s.StatusAt, Template: s.Template, Studio: s.Studio, Logs: s.Logs, Tls: s.Tls, Operation: s.Operation}
	if p.StackApiPort != nil && p.StackDbPort != nil && p.StackPoolerPort != nil {
		out.Ports.Api, out.Ports.Db, out.Ports.Pooler = int(*p.StackApiPort), int(*p.StackDbPort), int(*p.StackPoolerPort)
	}
	out.Log = tailFile(filepath.Join(h.stackLayout(p.Ref).Dir, stackLogName), 200)
	studioOn := s.Studio
	if !studioOn {
		disabled := api.StackDetailStudioStateDisabled
		out.StudioState = &disabled
	}

	if !h.deps.Config.Provisioning.Enabled {
		msg := "provisioning is off on this server, so Supermixer doesn't ask Docker about the stack"
		out.ServicesError = &msg
		return out, nil
	}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	services, err := h.compose(p.Ref).PS(pctx)
	if err != nil {
		msg := err.Error()
		out.ServicesError = &msg
		return out, nil
	}
	list := make([]struct {
		Health  string `json:"health"`
		Service string `json:"service"`
		State   string `json:"state"`
		Status  string `json:"status"`
	}, len(services))
	studio := api.StackDetailStudioStateStopped
	if !studioOn {
		studio = api.StackDetailStudioStateDisabled
	}
	for i, sv := range services {
		list[i].Service, list[i].State, list[i].Health, list[i].Status = sv.Service, sv.State, sv.Health, sv.Status
		// A Studio container running is reported as running, even if it
		// should be off: that's what's there.
		if sv.Service == "studio" && sv.State == "running" {
			studio = api.StackDetailStudioStateRunning
		}
	}
	out.StudioState = &studio
	out.Services = &list
	return out, nil
}

// tailFile returns about the last n lines of a file (empty if it's missing).
func tailFile(path string, n int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const max = 64 * 1024
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	start := info.Size() - max
	if start < 0 {
		start = 0
	}
	b := make([]byte, info.Size()-start)
	if _, err := f.ReadAt(b, start); err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if start > 0 && len(lines) > 0 {
		lines = lines[1:] // probably cut mid-line
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func (h *handlers) StackAction(ctx context.Context, req api.StackActionRequestObject) (api.StackActionResponseObject, error) {
	a, err := h.loadProject(ctx, req.Ref, rbac.ProjectUpdate, "start or stop this project's stack")
	if err != nil {
		return nil, err
	}
	p := a.Project()
	if h.stackOf(p) == nil {
		return nil, newError(http.StatusNotFound, "this project is a stack Supermixer connects to, not one it created")
	}
	if !h.deps.Config.Provisioning.Enabled {
		return nil, errProvisioningOff()
	}
	status := p.StackStatus.StackStatus
	if status == db.StackStatusDeleting {
		return nil, conflict("the stack is being deleted")
	}
	if _, err := os.Stat(h.stackLayout(p.Ref).Dir); err != nil {
		return nil, newError(http.StatusConflict, "the stack's folder %s is missing", h.stackLayout(p.Ref).Dir)
	}
	c := h.compose(p.Ref)
	var started bool
	var action string
	switch req.Action {
	case "start":
		action = "project.stack_started"
		started = h.runStack(ctx, p, api.StackOperationStarting, db.StackStatusRunning, h.upStack(p.Ref))
	case "stop":
		action = "project.stack_stopped"
		started = h.runStack(ctx, p, api.StackOperationStopping, db.StackStatusPaused, c.Stop)
	case "restart":
		action = "project.stack_restarted"
		started = h.runStack(ctx, p, api.StackOperationRestarting, db.StackStatusRunning, func(ctx context.Context, log io.Writer) error {
			if err := c.Restart(ctx, log); err != nil {
				return err
			}
			return h.ensureDatabase(ctx, p.Ref, log)
		})
	default:
		return nil, badRequest("unknown action")
	}
	if !started {
		return nil, conflict("the stack is busy with another operation; wait for it to finish")
	}
	h.audit(ctx, h.deps.Store.Queries, auditEntry{OrgID: &p.OrganizationID, ProjectID: &p.ID, Action: action,
		TargetType: "project", TargetID: p.Ref, TargetName: p.Name})
	out, err := h.stackDetail(ctx, p)
	if err != nil {
		return nil, err
	}
	return api.StackAction202JSONResponse(out), nil
}

// deleteManaged tears a created stack down, then removes the project.
func (h *handlers) deleteManaged(ctx context.Context, p db.Project) error {
	if !h.deps.Config.Provisioning.Enabled {
		return newError(http.StatusConflict, "turn provisioning on to delete this project: Supermixer created its stack and removes it with the project")
	}
	if h.stacks.current(p.Ref) != nil {
		return conflict("the stack is busy with another operation; wait for it to finish")
	}
	// Saved first: the operation may finish (and remove the row) at once.
	if _, err := h.deps.Store.Queries.SetStackStatus(ctx, db.SetStackStatusParams{
		ID: p.ID, StackStatus: db.NullStackStatus{StackStatus: db.StackStatusDeleting, Valid: true},
	}); err != nil {
		return err
	}
	layout := h.stackLayout(p.Ref)
	c := h.compose(p.Ref)
	started := h.runStack(ctx, p, api.StackOperationDeleting, db.StackStatusFailed, func(ctx context.Context, log io.Writer) error {
		if _, err := os.Stat(layout.Dir); err == nil {
			if err := c.Down(ctx, log); err != nil {
				return err
			}
			// Database volumes left by restores, which down doesn't know.
			if err := c.RemoveProjectVolumes(ctx, log); err != nil {
				return err
			}
			if err := provision.RemoveStackDir(ctx, h.deps.Config.Provisioning.Docker, layout.Dir, log); err != nil {
				return err
			}
		}
		remote, err := h.deps.Store.Queries.ListProjectRemoteBackups(ctx, p.ID)
		if err != nil {
			return err
		}
		if err := h.deps.Store.InTx(ctx, func(q *db.Queries) error {
			h.audit(ctx, q, auditEntry{OrgID: &p.OrganizationID, Action: "project.deleted", TargetType: "project",
				TargetID: p.Ref, TargetName: p.Name, Metadata: map[string]any{"managed": true}})
			return q.DeleteProject(ctx, p.ID) // its backups' rows go with it
		}); err != nil {
			return err
		}
		// And their files, as on Supabase.
		if err := os.RemoveAll(filepath.Join(h.deps.Config.Provisioning.BackupsDir, p.Ref)); err != nil {
			h.deps.Logger.Warn("removing a deleted project's backups", "ref", p.Ref, "err", err)
		}
		h.removeRemoteCopies(ctx, p.Ref, remote)
		return nil
	})
	if !started {
		// Another operation slipped in; put the status back.
		_, _ = h.deps.Store.Queries.SetStackStatus(ctx, db.SetStackStatusParams{ID: p.ID, StackStatus: p.StackStatus, StackError: p.StackError})
		return conflict("the stack is busy with another operation; wait for it to finish")
	}
	h.pools.Forget(p.Ref)
	return nil
}

func (h *handlers) RevealStudioLogin(ctx context.Context, req api.RevealStudioLoginRequestObject) (api.RevealStudioLoginResponseObject, error) {
	a, err := h.loadProject(ctx, req.Ref, rbac.ProjectSecretsRead, "view this stack's Studio login")
	if err != nil {
		return nil, err
	}
	p := a.Project()
	if h.stackOf(p) == nil {
		return nil, newError(http.StatusNotFound, "this project is a stack Supermixer connects to; its Studio login is set where it runs")
	}
	env, err := provision.ReadEnv(h.stackLayout(p.Ref).Dir)
	if err != nil {
		return nil, newError(http.StatusConflict, "can't read the stack's settings: %v", err)
	}
	if env["DASHBOARD_USERNAME"] == "" || env["DASHBOARD_PASSWORD"] == "" {
		return nil, newError(http.StatusConflict, "the stack's .env has no Studio login")
	}
	h.audit(ctx, nil, auditEntry{OrgID: &p.OrganizationID, ProjectID: &p.ID, Action: "project.secrets_revealed",
		TargetType: "project", TargetID: p.Ref, TargetName: p.Name, Metadata: map[string]any{"secret": "studio_login"}})
	return api.RevealStudioLogin200JSONResponse{Username: env["DASHBOARD_USERNAME"], Password: env["DASHBOARD_PASSWORD"]}, nil
}
