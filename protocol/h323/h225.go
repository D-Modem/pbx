// Package h323 has the messages of H.323: the call signal messages of
// H.225.0 (Q.931 with an H323-UserInformation element), the RAS
// messages of H.225.0 and the control messages of H.245. The types
// describe the subset of the ASN.1 that D-PBX uses. Package per
// encodes them.
//
// Fields that D-PBX does not use, but that come before fields that it
// uses, have the type per.Open. They keep their octets.
package h323

import (
	"encoding/asn1"

	"github.com/D-Modem/pbx/protocol/per"
)

// ProtocolID is the H.225.0 version 4 protocol identifier.
var ProtocolID = asn1.ObjectIdentifier{0, 0, 8, 2250, 0, 4}

// UserInformation is H323-UserInformation, the content of the
// user-user information element of each call signal message.
type UserInformation struct {
	_        struct{} `per:"ext"`
	PDU      UUPDU
	UserData *UserData `per:"opt"`
}

// UserData is the user-data component of H323-UserInformation.
type UserData struct {
	_             struct{} `per:"ext"`
	Discriminator int      `per:"lb=0,ub=255"`
	Info          []byte   `per:"lb=1,ub=131"`
}

// UUPDU is H323-UU-PDU.
type UUPDU struct {
	_                  struct{} `per:"ext"`
	Body               Body
	NonStandardData    *NonStandardParameter `per:"opt"`
	H4501              per.Open              `per:"add"`
	H245Tunnelling     bool                  `per:"add"`
	H245Control        [][]byte              `per:"add"`
	NonStandardControl per.Open              `per:"add"`
	CallLinkage        per.Open              `per:"add"`
	Tunnelled          per.Open              `per:"add"`
	ProvisionalResp    per.Open              `per:"add"`
}

// Body is the h323-message-body CHOICE.
type Body struct {
	_               struct{} `per:"choice,ext"`
	Setup           *Setup
	CallProceeding  *CallProceeding
	Connect         *Connect
	Alerting        *Alerting
	Information     *Information
	ReleaseComplete *ReleaseComplete
	Facility        *Facility
	Progress        *Progress `per:"add"`
	Empty           *per.Null `per:"add"`
	Status          per.Open  `per:"add"`
	StatusInquiry   per.Open  `per:"add"`
	SetupAck        per.Open  `per:"add"`
	Notify          per.Open  `per:"add"`
}

// The values of Setup.ConferenceGoal.
const (
	GoalCreate = iota
	GoalJoin
	GoalInvite
)

// Setup is Setup-UUIE.
type Setup struct {
	_                     struct{} `per:"ext"`
	ProtocolIdentifier    asn1.ObjectIdentifier
	H245Address           *TransportAddress `per:"opt"`
	SourceAddress         []AliasAddress    `per:"opt"`
	SourceInfo            EndpointType
	DestinationAddress    []AliasAddress    `per:"opt"`
	DestCallSignalAddress *TransportAddress `per:"opt"`
	DestExtraCallInfo     []AliasAddress    `per:"opt"`
	DestExtraCRV          []int             `per:"opt,e.lb=0,e.ub=65535"`
	ActiveMC              bool
	ConferenceID          []byte          `per:"lb=16,ub=16"`
	ConferenceGoal        int             `per:"choice=3,ext"`
	CallServices          *QseriesOptions `per:"opt"`
	CallType              int             `per:"choice=4,ext"`

	SourceCallSignalAddress *TransportAddress `per:"add"`
	RemoteExtensionAddress  per.Open          `per:"add"`
	CallIdentifier          CallIdentifier    `per:"add"`
	H245SecurityCapability  per.Open          `per:"add"`
	Tokens                  per.Open          `per:"add"`
	CryptoTokens            per.Open          `per:"add"`
	FastStart               [][]byte          `per:"add"`
	MediaWaitForConnect     bool              `per:"add"`
	CanOverlapSend          bool              `per:"add"`
	EndpointIdentifier      per.Open          `per:"add"`
	MultipleCalls           bool              `per:"add"`
	MaintainConnection      bool              `per:"add"`
	ConnectionParameters    per.Open          `per:"add"`
	Language                per.Open          `per:"add"`
	PresentationIndicator   *int              `per:"add,choice=3,ext"`
	ScreeningIndicator      per.Open          `per:"add"`
	ServiceControl          per.Open          `per:"add"`
	SymmetricOperation      per.Open          `per:"add"`
	Capacity                per.Open          `per:"add"`
	CircuitInfo             per.Open          `per:"add"`
	DesiredProtocols        per.Open          `per:"add"`
	NeededFeatures          per.Open          `per:"add"`
	DesiredFeatures         per.Open          `per:"add"`
	SupportedFeatures       per.Open          `per:"add"`
	ParallelH245Control     per.Open          `per:"add"`
	AdditionalSource        per.Open          `per:"add"`
	HopCount                per.Open          `per:"add"`
	DisplayName             []DisplayName     `per:"add"`
}

// CallProceeding is CallProceeding-UUIE.
type CallProceeding struct {
	_                  struct{} `per:"ext"`
	ProtocolIdentifier asn1.ObjectIdentifier
	DestinationInfo    EndpointType
	H245Address        *TransportAddress `per:"opt"`

	CallIdentifier     CallIdentifier `per:"add"`
	H245SecurityMode   per.Open       `per:"add"`
	Tokens             per.Open       `per:"add"`
	CryptoTokens       per.Open       `per:"add"`
	FastStart          [][]byte       `per:"add"`
	MultipleCalls      bool           `per:"add"`
	MaintainConnection bool           `per:"add"`
	FastConnectRefused *per.Null      `per:"add"`
}

// Alerting is Alerting-UUIE.
type Alerting struct {
	_                  struct{} `per:"ext"`
	ProtocolIdentifier asn1.ObjectIdentifier
	DestinationInfo    EndpointType
	H245Address        *TransportAddress `per:"opt"`

	CallIdentifier     CallIdentifier `per:"add"`
	H245SecurityMode   per.Open       `per:"add"`
	Tokens             per.Open       `per:"add"`
	CryptoTokens       per.Open       `per:"add"`
	FastStart          [][]byte       `per:"add"`
	MultipleCalls      bool           `per:"add"`
	MaintainConnection bool           `per:"add"`
	AlertingAddress    per.Open       `per:"add"`
	Presentation       per.Open       `per:"add"`
	Screening          per.Open       `per:"add"`
	FastConnectRefused *per.Null      `per:"add"`
}

// Connect is Connect-UUIE.
type Connect struct {
	_                  struct{} `per:"ext"`
	ProtocolIdentifier asn1.ObjectIdentifier
	H245Address        *TransportAddress `per:"opt"`
	DestinationInfo    EndpointType
	ConferenceID       []byte `per:"lb=16,ub=16"`

	CallIdentifier     CallIdentifier `per:"add"`
	H245SecurityMode   per.Open       `per:"add"`
	Tokens             per.Open       `per:"add"`
	CryptoTokens       per.Open       `per:"add"`
	FastStart          [][]byte       `per:"add"`
	MultipleCalls      bool           `per:"add"`
	MaintainConnection bool           `per:"add"`
	Language           per.Open       `per:"add"`
	ConnectedAddress   per.Open       `per:"add"`
	Presentation       per.Open       `per:"add"`
	Screening          per.Open       `per:"add"`
	FastConnectRefused *per.Null      `per:"add"`
}

// Information is Information-UUIE.
type Information struct {
	_                  struct{} `per:"ext"`
	ProtocolIdentifier asn1.ObjectIdentifier

	CallIdentifier CallIdentifier `per:"add"`
}

// The values of ReleaseComplete.Reason (ReleaseCompleteReason).
const (
	ReasonNoBandwidth = iota
	ReasonGatekeeperResources
	ReasonUnreachableDestination
	ReasonDestinationRejection
	ReasonInvalidRevision
	ReasonNoPermission
	ReasonUnreachableGatekeeper
	ReasonGatewayResources
	ReasonBadFormatAddress
	ReasonAdaptiveBusy
	ReasonInConf
	ReasonUndefined
	ReasonFacilityCallDeflection
	ReasonSecurityDenied
	ReasonCalledPartyNotRegistered
	ReasonCallerNotRegistered
)

// ReleaseComplete is ReleaseComplete-UUIE.
type ReleaseComplete struct {
	_                  struct{} `per:"ext"`
	ProtocolIdentifier asn1.ObjectIdentifier
	Reason             *int `per:"opt,choice=12,ext"`

	CallIdentifier CallIdentifier `per:"add"`
}

// The values of Facility.Reason (FacilityReason).
const (
	FacilityRouteToGatekeeper = iota
	FacilityCallForwarded
	FacilityRouteToMC
	FacilityUndefined
	FacilityConferenceList
	FacilityStartH245
	FacilityNoH245
	FacilityNewTokens
	FacilityFeatureSetUpdate
	FacilityForwardedElements
	FacilityTransportedInfo
)

// Facility is Facility-UUIE.
type Facility struct {
	_                       struct{} `per:"ext"`
	ProtocolIdentifier      asn1.ObjectIdentifier
	AlternativeAddress      *TransportAddress `per:"opt"`
	AlternativeAliasAddress []AliasAddress    `per:"opt"`
	ConferenceID            []byte            `per:"opt,lb=16,ub=16"`
	Reason                  int               `per:"choice=4,ext"`

	CallIdentifier         CallIdentifier    `per:"add"`
	DestExtraCallInfo      per.Open          `per:"add"`
	RemoteExtensionAddress per.Open          `per:"add"`
	Tokens                 per.Open          `per:"add"`
	CryptoTokens           per.Open          `per:"add"`
	Conferences            per.Open          `per:"add"`
	H245Address            *TransportAddress `per:"add"`
	FastStart              [][]byte          `per:"add"`
	MultipleCalls          bool              `per:"add"`
	MaintainConnection     bool              `per:"add"`
}

// Progress is Progress-UUIE.
type Progress struct {
	_                  struct{} `per:"ext"`
	ProtocolIdentifier asn1.ObjectIdentifier
	DestinationInfo    EndpointType
	H245Address        *TransportAddress `per:"opt"`
	CallIdentifier     CallIdentifier
	H245SecurityMode   *H245Security `per:"opt"`
	Tokens             []ClearToken  `per:"opt"`
	CryptoTokens       []ClearToken  `per:"opt"`
	FastStart          [][]byte      `per:"opt"`
}

// H245Security is a placeholder: D-PBX does not decode it. A message
// that has it in a root component fails to decode.
type H245Security struct {
	_      struct{}  `per:"choice,ext"`
	Absent *per.Null `per:"add"`
}

// ClearToken is a placeholder, as H245Security.
type ClearToken = H245Security

// TransportAddress is the H.225.0 TransportAddress CHOICE.
type TransportAddress struct {
	_             struct{} `per:"choice,ext"`
	IP            *IPAddress
	IPSourceRoute *IPSourceRoute
	IPX           *IPXAddress
	IP6           *IP6Address
	NetBios       *[]byte `per:"lb=16,ub=16"`
	NSAP          *[]byte `per:"lb=1,ub=20"`
	NonStandard   *NonStandardParameter
}

// IPAddress is an IPv4 address and a port.
type IPAddress struct {
	IP   []byte `per:"lb=4,ub=4"`
	Port int    `per:"lb=0,ub=65535"`
}

// IPSourceRoute is the ipSourceRoute alternative.
type IPSourceRoute struct {
	_       struct{} `per:"ext"`
	IP      []byte   `per:"lb=4,ub=4"`
	Port    int      `per:"lb=0,ub=65535"`
	Route   [][]byte `per:"e.lb=4,e.ub=4"`
	Routing int      `per:"choice=2,ext"`
}

// IPXAddress is the ipxAddress alternative.
type IPXAddress struct {
	Node   []byte `per:"lb=6,ub=6"`
	NetNum []byte `per:"lb=4,ub=4"`
	Port   []byte `per:"lb=2,ub=2"`
}

// IP6Address is an IPv6 address and a port.
type IP6Address struct {
	_    struct{} `per:"ext"`
	IP   []byte   `per:"lb=16,ub=16"`
	Port int      `per:"lb=0,ub=65535"`
}

// AliasAddress is the AliasAddress CHOICE.
type AliasAddress struct {
	_            struct{}          `per:"choice,ext"`
	DialedDigits *string           `per:"lb=1,ub=128,alpha=dialed"`
	H323ID       *string           `per:"lb=1,ub=256,bmp"`
	URL          *string           `per:"add,lb=1,ub=512"`
	Transport    *TransportAddress `per:"add"`
	Email        *string           `per:"add,lb=1,ub=512"`
	PartyNumber  *PartyNumber      `per:"add"`
}

// PartyNumber is the PartyNumber CHOICE.
type PartyNumber struct {
	_        struct{} `per:"choice,ext"`
	E164     *TypedNumber
	Data     *string `per:"lb=1,ub=128,alpha=dialed"`
	Telex    *string `per:"lb=1,ub=128,alpha=dialed"`
	Private  *TypedNumber
	National *string `per:"lb=1,ub=128,alpha=dialed"`
}

// TypedNumber is PublicPartyNumber and PrivatePartyNumber.
type TypedNumber struct {
	Type   int    `per:"choice=6,ext"`
	Digits string `per:"lb=1,ub=128,alpha=dialed"`
}

// DisplayName is the DisplayName SEQUENCE.
type DisplayName struct {
	Language *string `per:"opt"`
	Name     string  `per:"lb=1,ub=80,bmp"`
}

// EndpointType is the EndpointType SEQUENCE.
type EndpointType struct {
	_               struct{}              `per:"ext"`
	NonStandardData *NonStandardParameter `per:"opt"`
	Vendor          *VendorIdentifier     `per:"opt"`
	Gatekeeper      *InfoBlock            `per:"opt"`
	Gateway         *GatewayInfo          `per:"opt"`
	MCU             *GatewayInfo          `per:"opt"`
	Terminal        *InfoBlock            `per:"opt"`
	MC              bool
	UndefinedNode   bool
}

// InfoBlock is TerminalInfo and GatekeeperInfo.
type InfoBlock struct {
	_               struct{}              `per:"ext"`
	NonStandardData *NonStandardParameter `per:"opt"`
}

// GatewayInfo is GatewayInfo. McuInfo has the same encoding when
// Protocol is absent.
type GatewayInfo struct {
	_               struct{}              `per:"ext"`
	Protocol        []SupportedProtocols  `per:"opt"`
	NonStandardData *NonStandardParameter `per:"opt"`
}

// SupportedProtocols is the SupportedProtocols CHOICE.
type SupportedProtocols struct {
	_           struct{} `per:"choice,ext"`
	NonStandard *NonStandardParameter
	H310        *Caps
	H320        *Caps
	H321        *Caps
	H322        *Caps
	H323        *Caps
	H324        *Caps
	Voice       *Caps
	T120Only    *Caps
}

// Caps is H310Caps, H323Caps, VoiceCaps and the others of the same
// form.
type Caps struct {
	_                 struct{}              `per:"ext"`
	NonStandardData   *NonStandardParameter `per:"opt"`
	DataRates         per.Open              `per:"add"`
	SupportedPrefixes per.Open              `per:"add"`
}

// VendorIdentifier is the VendorIdentifier SEQUENCE.
type VendorIdentifier struct {
	_         struct{} `per:"ext"`
	Vendor    H221NonStandard
	ProductID []byte `per:"opt,lb=1,ub=256"`
	VersionID []byte `per:"opt,lb=1,ub=256"`
}

// H221NonStandard is the H221NonStandard SEQUENCE.
type H221NonStandard struct {
	_                struct{} `per:"ext"`
	T35CountryCode   int      `per:"lb=0,ub=255"`
	T35Extension     int      `per:"lb=0,ub=255"`
	ManufacturerCode int      `per:"lb=0,ub=65535"`
}

// NonStandardParameter is the NonStandardParameter SEQUENCE.
type NonStandardParameter struct {
	ID   NonStandardIdentifier
	Data []byte
}

// NonStandardIdentifier is the NonStandardIdentifier CHOICE.
type NonStandardIdentifier struct {
	_      struct{} `per:"choice,ext"`
	Object *asn1.ObjectIdentifier
	H221   *H221NonStandard
}

// CallIdentifier is the CallIdentifier SEQUENCE.
type CallIdentifier struct {
	_    struct{} `per:"ext"`
	GUID []byte   `per:"lb=16,ub=16"`
}

// QseriesOptions is the QseriesOptions SEQUENCE.
type QseriesOptions struct {
	_    struct{} `per:"ext"`
	Q932 bool
	Q951 bool
	Q952 bool
	Q953 bool
	Q955 bool
	Q956 bool
	Q957 bool
	Q954 Q954Details
}

// Q954Details is the Q954Details SEQUENCE.
type Q954Details struct {
	_                 struct{} `per:"ext"`
	ConferenceCalling bool
	ThreePartyService bool
}
