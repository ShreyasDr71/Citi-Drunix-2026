package contract

import (
	"regexp"
	"slices"
	"strings"

	"capitaljaal/chaincode/codes"
	"capitaljaal/chaincode/model"
)

// Participants, identities and network configuration (T3).
//
// Trust boundary (documented, demo-grade): the first certificate of an
// organisation to call Bootstrap in a workspace becomes that org's
// administrator there. In a pilot this is replaced by a check of the
// certificate's admin OU, issued by the org's own CA.

func init() {
	register("Bootstrap", bootstrap, false, true)
	write("RegisterParticipant", registerParticipant)
	write("SetConfig", setConfig)
	query("ReadParticipant", readParticipant)
	query("WhoAmI", whoAmI)
}

var identityKeyShape = regexp.MustCompile(`^[A-Za-z0-9.-]{1,64}:[0-9a-f]{64}$`)

type BootstrapReq struct {
	WSReq
	ParticipantID string     `json:"participantId"`
	Role          model.Role `json:"role"`
	NameRef       string     `json:"nameRef"`
}

func bootstrap(c *Ctx, r BootstrapReq) (any, error) {
	var adm model.OrgAdmin
	found, err := c.get(model.OrgAdminKey(c.WS, c.Ident.MSPID), &adm)
	if err != nil {
		return nil, err
	}
	if found {
		return nil, codes.New(codes.AdminRequired, "%s already has an administrator in this workspace; ask it to register you", c.Ident.MSPID)
	}
	p, err := c.newParticipant(r.ParticipantID, r.Role, true, r.NameRef, c.Ident.Key())
	if err != nil {
		return nil, err
	}
	adm = model.OrgAdmin{MSPID: c.Ident.MSPID, ParticipantID: p.ID}
	if err := c.create(model.OrgAdminKey(c.WS, c.Ident.MSPID), model.DocOrgAdmin, c.Ident.MSPID, &adm); err != nil {
		return nil, err
	}
	c.Actor = p
	c.Say("%s bootstrapped as administrator of %s", p.ID, p.MSPID)
	return p, nil
}

type RegisterParticipantReq struct {
	WSReq
	ParticipantID string     `json:"participantId"`
	Role          model.Role `json:"role"`
	Admin         bool       `json:"admin"`
	NameRef       string     `json:"nameRef"`
	// IdentityKey is "<MSP ID>:<hex SHA-256 of the new member's certificate>".
	IdentityKey string `json:"identityKey"`
}

func registerParticipant(c *Ctx, r RegisterParticipantReq) (any, error) {
	if !c.Actor.Admin {
		return nil, codes.New(codes.AdminRequired, "%s is not an administrator", c.Actor.ID)
	}
	if !identityKeyShape.MatchString(r.IdentityKey) {
		return nil, codes.New(codes.BadRequest, "identityKey must be <MSP ID>:<64 hex>")
	}
	if mspOf(r.IdentityKey) != c.Actor.MSPID {
		return nil, codes.New(codes.AdminRequired, "an administrator of %s may register only members of %s", c.Actor.MSPID, c.Actor.MSPID)
	}
	p, err := c.newParticipant(r.ParticipantID, r.Role, r.Admin, r.NameRef, r.IdentityKey)
	if err != nil {
		return nil, err
	}
	c.Say("%s registered %s as %s", c.Actor.ID, p.ID, p.Role)
	return p, nil
}

func mspOf(identityKey string) string {
	msp, _, _ := strings.Cut(identityKey, ":")
	return msp
}

// newParticipant creates a participant and links one identity to it.
func (c *Ctx) newParticipant(id string, role model.Role, admin bool, nameRef, identityKey string) (*model.Participant, error) {
	if err := model.ValidID("participantId", id); err != nil {
		return nil, err
	}
	if !slices.Contains(model.Roles, role) {
		return nil, codes.New(codes.BadRequest, "unknown role %q", role)
	}
	msp := mspOf(identityKey)
	if !model.RoleAllowedIn(role, msp) {
		return nil, codes.New(codes.RoleNotPermitted, "role %s cannot be held by %s", role, msp)
	}
	if nameRef != "" {
		if err := model.ValidDigest("nameRef", nameRef); err != nil {
			return nil, err
		}
	}
	linked, err := c.exists(model.IdentityKey(c.WS, identityKey))
	if err != nil {
		return nil, err
	}
	if linked {
		return nil, codes.New(codes.IdentityRegistered, "%s", identityKey)
	}
	taken, err := c.exists(model.ParticipantKey(c.WS, id))
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, codes.New(codes.AlreadyExists, "participant %s", id)
	}
	p := &model.Participant{MSPID: msp, Role: role, Admin: admin, NameRef: nameRef}
	if err := c.create(model.ParticipantKey(c.WS, id), model.DocParticipant, id, p); err != nil {
		return nil, err
	}
	link := &model.IdentityLink{IdentityKey: identityKey, ParticipantID: id}
	if err := c.create(model.IdentityKey(c.WS, identityKey), model.DocIdentity, identityKey, link); err != nil {
		return nil, err
	}
	return p, nil
}

// requireRole refuses callers whose role is not one of roles.
func (c *Ctx) requireRole(roles ...model.Role) error {
	if !slices.Contains(roles, c.Actor.Role) {
		return codes.New(codes.RoleNotPermitted, "%s is %s; %s needs %v", c.Actor.ID, c.Actor.Role, c.Fn, roles)
	}
	return nil
}

// participant loads a named participant, optionally requiring a role.
func (c *Ctx) participant(id string, role model.Role) (*model.Participant, error) {
	if err := model.ValidID("participant", id); err != nil {
		return nil, err
	}
	var p model.Participant
	found, err := c.get(model.ParticipantKey(c.WS, id), &p)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, codes.New(codes.UnknownParticipant, "%s", id)
	}
	if role != "" && p.Role != role {
		return nil, codes.New(codes.WrongParticipantRole, "%s is %s, not %s", id, p.Role, role)
	}
	return &p, nil
}

type SetConfigReq struct {
	WSReq
	ReservationTTLSeconds int64  `json:"reservationTtlSeconds"`
	MaxOpenReservations   int    `json:"maxOpenReservations"`
	RateMaxAgeSeconds     int64  `json:"rateMaxAgeSeconds"`
	ExpectedVersion       *int64 `json:"expectedVersion,omitempty"`
}

func setConfig(c *Ctx, r SetConfigReq) (any, error) {
	if err := c.requireRole(model.RoleOperator); err != nil {
		return nil, err
	}
	if r.ReservationTTLSeconds < 60 || r.ReservationTTLSeconds > 7*24*3600 ||
		r.MaxOpenReservations < 1 || r.MaxOpenReservations > 50 ||
		r.RateMaxAgeSeconds < 60 || r.RateMaxAgeSeconds > 30*24*3600 {
		return nil, codes.New(codes.BadRequest, "config out of range: TTL 60s-7d, open reservations 1-50, rate age 60s-30d")
	}
	cfg, found, err := c.loadConfig()
	if err != nil {
		return nil, err
	}
	cfg.ReservationTTLSeconds = r.ReservationTTLSeconds
	cfg.MaxOpenReservations = r.MaxOpenReservations
	cfg.RateMaxAgeSeconds = r.RateMaxAgeSeconds
	c.Say("%s set reservation lifetime %ds, at most %d open reservations per invoice", c.Actor.ID, r.ReservationTTLSeconds, r.MaxOpenReservations)
	if found {
		if err := checkVersion(&cfg.Base, r.ExpectedVersion); err != nil {
			return nil, err
		}
		return cfg, c.update(model.ConfigKey(c.WS), &cfg)
	}
	return cfg, c.create(model.ConfigKey(c.WS), model.DocConfig, "config", &cfg)
}

// loadConfig returns the workspace config, or the default if none is set.
func (c *Ctx) loadConfig() (model.Config, bool, error) {
	var cfg model.Config
	found, err := c.get(model.ConfigKey(c.WS), &cfg)
	if err != nil {
		return cfg, false, err
	}
	if !found {
		return model.DefaultConfig(c.WS), false, nil
	}
	return cfg, true, nil
}

type ParticipantReq struct {
	WSReq
	ParticipantID string `json:"participantId"`
}

func readParticipant(c *Ctx, r ParticipantReq) (any, error) {
	return c.participant(r.ParticipantID, "")
}

func whoAmI(c *Ctx, _ WSReq) (any, error) { return c.Actor, nil }
