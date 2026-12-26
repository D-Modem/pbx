package h323

import (
	"encoding/asn1"

	"github.com/D-Modem/pbx/protocol/per"
)

// H245ProtocolID is the H.245 version 7 protocol identifier.
var H245ProtocolID = asn1.ObjectIdentifier{0, 0, 8, 245, 0, 7}

// Control is MultimediaSystemControlMessage, one H.245 message.
type Control struct {
	_          struct{} `per:"choice,ext"`
	Request    *Request
	Response   *Response
	Command    *Command
	Indication *Indication
}

// Request is RequestMessage.
type Request struct {
	_                   struct{} `per:"choice,ext"`
	NonStandard         *per.Unsupported
	MasterSlave         *MasterSlaveDetermination
	CapabilitySet       *TerminalCapabilitySet
	OpenLogicalChannel  *OpenLogicalChannel
	CloseLogicalChannel *CloseLogicalChannel
	RequestChannelClose *RequestChannelClose
	MultiplexEntrySend  *per.Unsupported
	RequestMultiplex    *per.Unsupported
	RequestMode         *per.Unsupported
	RoundTripDelay      *SequenceNumber
	MaintenanceLoop     *per.Unsupported
}

// Response is ResponseMessage.
type Response struct {
	_                      struct{} `per:"choice,ext"`
	NonStandard            *per.Unsupported
	MasterSlaveAck         *MasterSlaveAck
	MasterSlaveReject      *MasterSlaveReject
	CapabilitySetAck       *SequenceNumber
	CapabilitySetReject    *per.Unsupported
	OpenLogicalChannelAck  *OpenLogicalChannelAck
	OpenLogicalChannelRej  *OpenLogicalChannelReject
	CloseLogicalChannelAck *ChannelNumber
	RequestChannelCloseAck *ChannelNumber
	RequestChannelCloseRej *per.Unsupported
	MultiplexEntrySendAck  *per.Unsupported
	MultiplexEntrySendRej  *per.Unsupported
	RequestMultiplexAck    *per.Unsupported
	RequestMultiplexRej    *per.Unsupported
	RequestModeAck         *per.Unsupported
	RequestModeReject      *per.Unsupported
	RoundTripDelay         *SequenceNumber
	MaintenanceLoopAck     *per.Unsupported
	MaintenanceLoopReject  *per.Unsupported
}

// Command is CommandMessage.
type Command struct {
	_                  struct{} `per:"choice,ext"`
	NonStandard        *per.Unsupported
	MaintenanceLoopOff *per.Unsupported
	SendCapabilitySet  *per.Unsupported
	Encryption         *per.Unsupported
	FlowControl        *per.Unsupported
	EndSession         *EndSession
	Miscellaneous      *per.Unsupported
}

// Indication is IndicationMessage.
type Indication struct {
	_                     struct{} `per:"choice,ext"`
	NonStandard           *per.Unsupported
	FunctionNotUnderstood *per.Unsupported
	MasterSlaveRelease    *Release
	CapabilitySetRelease  *Release
	OpenChannelConfirm    *ChannelNumber
	RequestCloseRelease   *per.Unsupported
	MultiplexSendRelease  *per.Unsupported
	RequestMultiplexRel   *per.Unsupported
	RequestModeRelease    *per.Unsupported
	Miscellaneous         *per.Unsupported
	Jitter                *per.Unsupported
	H223Skew              *per.Unsupported
	NewATMVC              *per.Unsupported
	UserInput             *UserInput
}

// SequenceNumber is a SEQUENCE with one sequence number:
// TerminalCapabilitySetAck, RoundTripDelayRequest and
// RoundTripDelayResponse.
type SequenceNumber struct {
	_      struct{} `per:"ext"`
	Number int      `per:"lb=0,ub=255"`
}

// ChannelNumber is a SEQUENCE with one logical channel number:
// CloseLogicalChannelAck, RequestChannelCloseAck and
// OpenLogicalChannelConfirm.
type ChannelNumber struct {
	_       struct{} `per:"ext"`
	Channel int      `per:"lb=1,ub=65535"`
}

// Release is an empty extensible SEQUENCE: MasterSlaveDeterminationRelease
// and TerminalCapabilitySetRelease.
type Release struct {
	_ struct{} `per:"ext"`
}

// MasterSlaveDetermination is the MasterSlaveDetermination request.
type MasterSlaveDetermination struct {
	_            struct{} `per:"ext"`
	TerminalType int      `per:"lb=0,ub=255"`
	Number       int      `per:"lb=0,ub=16777215"`
}

// The values of MasterSlaveAck.Decision.
const (
	DecisionMaster = iota
	DecisionSlave
)

// MasterSlaveAck is MasterSlaveDeterminationAck. Decision is the role
// of the receiver of the ack.
type MasterSlaveAck struct {
	_        struct{} `per:"ext"`
	Decision int      `per:"choice=2"`
}

// MasterSlaveReject is MasterSlaveDeterminationReject.
type MasterSlaveReject struct {
	_     struct{} `per:"ext"`
	Cause int      `per:"choice=1,ext"`
}

// TerminalCapabilitySet is the TerminalCapabilitySet request.
type TerminalCapabilitySet struct {
	_                     struct{} `per:"ext"`
	SequenceNumber        int      `per:"lb=0,ub=255"`
	ProtocolIdentifier    asn1.ObjectIdentifier
	MultiplexCapability   *MultiplexCapability   `per:"opt"`
	CapabilityTable       []CapabilityTableEntry `per:"opt,lb=1,ub=256"`
	CapabilityDescriptors []CapabilityDescriptor `per:"opt,lb=1,ub=256"`
}

// CapabilityTableEntry is one entry of a capability table.
type CapabilityTableEntry struct {
	Number     int         `per:"lb=1,ub=65535"`
	Capability *Capability `per:"opt"`
}

// CapabilityDescriptor is one set of capabilities that can be used
// together. Each element of Simultaneous is a list of alternative
// entry numbers.
type CapabilityDescriptor struct {
	Number       int     `per:"lb=0,ub=255"`
	Simultaneous [][]int `per:"opt,lb=1,ub=256,e.lb=1,e.ub=256,e.e.lb=1,e.e.ub=65535"`
}

// Capability is the Capability CHOICE.
type Capability struct {
	_                  struct{} `per:"choice,ext"`
	NonStandard        *NonStandardParameter245
	ReceiveVideo       *per.Unsupported
	TransmitVideo      *per.Unsupported
	ReceiveTransmitVid *per.Unsupported
	ReceiveAudio       *AudioCapability
	TransmitAudio      *AudioCapability
	ReceiveTransmitAud *AudioCapability
	ReceiveData        *per.Unsupported
	TransmitData       *per.Unsupported
	ReceiveTransmitDat *per.Unsupported
	H233Transmit       *bool
	H233Receive        *per.Unsupported
	Conference         per.Open             `per:"add"`
	H235Security       per.Open             `per:"add"`
	MaxPendingRepl     per.Open             `per:"add"`
	ReceiveUserInput   *UserInputCapability `per:"add"`
	TransmitUserInput  *UserInputCapability `per:"add"`
	ReceiveTransmitUI  *UserInputCapability `per:"add"`
}

// The values of UserInputCapability (a CHOICE). D-PBX uses only the
// NULL alternatives.
const (
	UserInputNonStandard = iota
	UserInputBasicString
	UserInputIA5String
	UserInputGeneralString
	UserInputDTMF
	UserInputHookflash
)

// UserInputCapability is UserInputCapability with the NULL
// alternatives only.
type UserInputCapability struct {
	_           struct{} `per:"choice,ext"`
	NonStandard *per.Unsupported
	Basic       *per.Null
	IA5         *per.Null
	General     *per.Null
	DTMF        *per.Null
	Hookflash   *per.Null
}

// AudioCapability is the AudioCapability CHOICE. The integers are the
// number of frames (for G.711: milliseconds) in one packet.
type AudioCapability struct {
	_           struct{} `per:"choice,ext"`
	NonStandard *NonStandardParameter245
	G711Alaw64k *int `per:"lb=1,ub=256"`
	G711Alaw56k *int `per:"lb=1,ub=256"`
	G711Ulaw64k *int `per:"lb=1,ub=256"`
	G711Ulaw56k *int `per:"lb=1,ub=256"`
	G722at64k   *int `per:"lb=1,ub=256"`
	G722at56k   *int `per:"lb=1,ub=256"`
	G722at48k   *int `per:"lb=1,ub=256"`
	G7231       *G7231
	G728        *int `per:"lb=1,ub=256"`
	G729        *int `per:"lb=1,ub=256"`
	G729AnnexA  *int `per:"lb=1,ub=256"`
	IS11172     *per.Unsupported
	IS13818     *per.Unsupported
}

// G7231 is the g7231 alternative of AudioCapability.
type G7231 struct {
	MaxFrames          int `per:"lb=1,ub=256"`
	SilenceSuppression bool
}

// NonStandardParameter245 is the H.245 NonStandardParameter.
type NonStandardParameter245 struct {
	ID   NonStandardIdentifier245
	Data []byte
}

// NonStandardIdentifier245 is the H.245 NonStandardIdentifier. It has
// no extension marker, which is not as in H.225.0.
type NonStandardIdentifier245 struct {
	_      struct{} `per:"choice"`
	Object *asn1.ObjectIdentifier
	H221   *H221NonStandard245
}

// H221NonStandard245 is the h221NonStandard alternative of the H.245
// NonStandardIdentifier.
type H221NonStandard245 struct {
	T35CountryCode   int `per:"lb=0,ub=255"`
	T35Extension     int `per:"lb=0,ub=255"`
	ManufacturerCode int `per:"lb=0,ub=65535"`
}

// MultiplexCapability is the MultiplexCapability CHOICE.
type MultiplexCapability struct {
	_           struct{} `per:"choice,ext"`
	NonStandard *NonStandardParameter245
	H222        *per.Unsupported
	H223        *per.Unsupported
	V76         *per.Unsupported
	H2250       *H2250Capability `per:"add"`
}

// H2250Capability is the H2250Capability SEQUENCE.
type H2250Capability struct {
	_                       struct{} `per:"ext"`
	MaximumAudioDelayJitter int      `per:"lb=0,ub=1023"`
	ReceiveMultipoint       MultipointCapability
	TransmitMultipoint      MultipointCapability
	ReceiveTransmitMultipt  MultipointCapability
	MCCapability            MCCapability
	RTCPVideoControl        bool
	MediaPacketization      MediaPacketizationCapability
}

// MultipointCapability is the MultipointCapability SEQUENCE.
type MultipointCapability struct {
	_                 struct{} `per:"ext"`
	Multicast         bool
	MultiUniCast      bool
	MediaDistribution []MediaDistributionCapability
}

// MediaDistributionCapability is the MediaDistributionCapability
// SEQUENCE.
type MediaDistributionCapability struct {
	_                  struct{} `per:"ext"`
	CentralizedControl bool
	DistributedControl bool
	CentralizedAudio   bool
	DistributedAudio   bool
	CentralizedVideo   bool
	DistributedVideo   bool
	CentralizedData    []per.Unsupported `per:"opt"`
	DistributedData    []per.Unsupported `per:"opt"`
}

// MCCapability is the mcCapability SEQUENCE.
type MCCapability struct {
	_             struct{} `per:"ext"`
	Centralized   bool
	Decentralized bool
}

// MediaPacketizationCapability is the MediaPacketizationCapability
// SEQUENCE.
type MediaPacketizationCapability struct {
	_     struct{} `per:"ext"`
	H261a bool
}

// OpenLogicalChannel is the OpenLogicalChannel request. In Fast Start,
// the Setup and the answer carry it.
type OpenLogicalChannel struct {
	_       struct{} `per:"ext"`
	Channel int      `per:"lb=1,ub=65535"`
	Forward ForwardParameters
	Reverse *ReverseParameters `per:"opt"`
}

// ForwardParameters is forwardLogicalChannelParameters: the media
// from the sender of the OpenLogicalChannel.
type ForwardParameters struct {
	_          struct{} `per:"ext"`
	PortNumber *int     `per:"opt,lb=0,ub=65535"`
	DataType   DataType
	Multiplex  MultiplexParameters
}

// ReverseParameters is reverseLogicalChannelParameters: the media to
// the sender of the OpenLogicalChannel.
type ReverseParameters struct {
	_         struct{} `per:"ext"`
	DataType  DataType
	Multiplex *ReverseMultiplex `per:"opt"`
}

// MultiplexParameters is the multiplexParameters CHOICE of the
// forward parameters.
type MultiplexParameters struct {
	_     struct{} `per:"choice,ext"`
	H222  *per.Unsupported
	H223  *per.Unsupported
	V76   *per.Unsupported
	H2250 *H2250Parameters `per:"add"`
	None  *per.Null        `per:"add"`
}

// ReverseMultiplex is the multiplexParameters CHOICE of the reverse
// parameters.
type ReverseMultiplex struct {
	_     struct{} `per:"choice,ext"`
	H223  *per.Unsupported
	V76   *per.Unsupported
	H2250 *H2250Parameters `per:"add"`
}

// DataType is the DataType CHOICE.
type DataType struct {
	_           struct{} `per:"choice,ext"`
	NonStandard *NonStandardParameter245
	Null        *per.Null
	Video       *per.Unsupported
	Audio       *AudioCapability
	Data        *per.Unsupported
	Encryption  *per.Unsupported
}

// H2250Parameters is H2250LogicalChannelParameters.
type H2250Parameters struct {
	_                   struct{}                  `per:"ext"`
	NonStandard         []NonStandardParameter245 `per:"opt"`
	SessionID           int                       `per:"lb=0,ub=255"`
	AssociatedSessionID *int                      `per:"opt,lb=1,ub=255"`
	MediaChannel        *Address                  `per:"opt"`
	MediaGuaranteed     *bool                     `per:"opt"`
	MediaControlChannel *Address                  `per:"opt"`
	ControlGuaranteed   *bool                     `per:"opt"`
	SilenceSuppression  *bool                     `per:"opt"`
	Destination         *TerminalLabel            `per:"opt"`
	DynamicRTPPayload   *int                      `per:"opt,lb=96,ub=127"`
	MediaPacketization  *MediaPacketization       `per:"opt"`
}

// H2250AckParameters is H2250LogicalChannelAckParameters.
type H2250AckParameters struct {
	_                   struct{}                  `per:"ext"`
	NonStandard         []NonStandardParameter245 `per:"opt"`
	SessionID           *int                      `per:"opt,lb=1,ub=255"`
	MediaChannel        *Address                  `per:"opt"`
	MediaControlChannel *Address                  `per:"opt"`
	DynamicRTPPayload   *int                      `per:"opt,lb=96,ub=127"`
	FlowControlToZero   bool                      `per:"add"`
}

// MediaPacketization is the mediaPacketization CHOICE.
type MediaPacketization struct {
	_     struct{} `per:"choice,ext"`
	H261a *per.Null
	RTP   *RTPPayloadType `per:"add"`
}

// RTPPayloadType is the RTPPayloadType SEQUENCE.
type RTPPayloadType struct {
	_           struct{} `per:"ext"`
	Descriptor  PayloadDescriptor
	PayloadType *int `per:"opt,lb=0,ub=127"`
}

// PayloadDescriptor is the payloadDescriptor CHOICE.
type PayloadDescriptor struct {
	_           struct{} `per:"choice,ext"`
	NonStandard *NonStandardParameter245
	RFC         *int `per:"lb=1,ub=32768,ext"`
	OID         *asn1.ObjectIdentifier
}

// TerminalLabel is the TerminalLabel SEQUENCE.
type TerminalLabel struct {
	_        struct{} `per:"ext"`
	MCU      int      `per:"lb=0,ub=192"`
	Terminal int      `per:"lb=0,ub=192"`
}

// Address is the H.245 TransportAddress CHOICE.
type Address struct {
	_         struct{} `per:"choice,ext"`
	Unicast   *UnicastAddress
	Multicast *per.Unsupported
}

// UnicastAddress is the UnicastAddress CHOICE.
type UnicastAddress struct {
	_           struct{} `per:"choice,ext"`
	IP          *IPAddress245
	IPX         *per.Unsupported
	IP6         *IPAddress245v6
	NetBios     *[]byte `per:"lb=16,ub=16"`
	SourceRoute *per.Unsupported
}

// IPAddress245 is the iPAddress alternative of UnicastAddress.
type IPAddress245 struct {
	_       struct{} `per:"ext"`
	Network []byte   `per:"lb=4,ub=4"`
	Port    int      `per:"lb=0,ub=65535"`
}

// IPAddress245v6 is the iP6Address alternative of UnicastAddress.
type IPAddress245v6 struct {
	_       struct{} `per:"ext"`
	Network []byte   `per:"lb=16,ub=16"`
	Port    int      `per:"lb=0,ub=65535"`
}

// OpenLogicalChannelAck is the OpenLogicalChannelAck response.
type OpenLogicalChannelAck struct {
	_             struct{}    `per:"ext"`
	Channel       int         `per:"lb=1,ub=65535"`
	Reverse       *AckReverse `per:"opt"`
	SeparateStack per.Open    `per:"add"`
	ForwardAck    *ForwardAck `per:"add"`
}

// AckReverse is reverseLogicalChannelParameters of the ack.
type AckReverse struct {
	_          struct{}             `per:"ext"`
	Channel    int                  `per:"lb=1,ub=65535"`
	PortNumber *int                 `per:"opt,lb=0,ub=65535"`
	Multiplex  *AckReverseMultiplex `per:"opt"`
}

// AckReverseMultiplex is the multiplexParameters CHOICE of AckReverse.
type AckReverseMultiplex struct {
	_     struct{} `per:"choice,ext"`
	H222  *per.Unsupported
	H2250 *H2250Parameters `per:"add"`
}

// ForwardAck is forwardMultiplexAckParameters.
type ForwardAck struct {
	_     struct{} `per:"choice,ext"`
	H2250 *H2250AckParameters
}

// The causes of OpenLogicalChannelReject.
const (
	RejectUnspecified = iota
	RejectUnsuitableReverse
	RejectDataTypeNotSupported
	RejectDataTypeNotAvailable
	RejectUnknownDataType
)

// OpenLogicalChannelReject is the OpenLogicalChannelReject response.
type OpenLogicalChannelReject struct {
	_       struct{} `per:"ext"`
	Channel int      `per:"lb=1,ub=65535"`
	Cause   int      `per:"choice=6,ext"`
}

// The values of CloseLogicalChannel.Source.
const (
	CloseUser = iota
	CloseLCSE
)

// CloseLogicalChannel is the CloseLogicalChannel request.
type CloseLogicalChannel struct {
	_       struct{} `per:"ext"`
	Channel int      `per:"lb=1,ub=65535"`
	Source  int      `per:"choice=2"`
}

// RequestChannelClose is the RequestChannelClose request.
type RequestChannelClose struct {
	_       struct{} `per:"ext"`
	Channel int      `per:"lb=1,ub=65535"`
}

// EndSession is EndSessionCommand.
type EndSession struct {
	_           struct{} `per:"choice,ext"`
	NonStandard *NonStandardParameter245
	Disconnect  *per.Null
	GSTN        *int `per:"choice=5,ext"`
}

// UserInput is UserInputIndication: the keys of the user.
type UserInput struct {
	_            struct{} `per:"choice,ext"`
	NonStandard  *NonStandardParameter245
	Alphanumeric *string    `per:"gen"`
	Support      per.Open   `per:"add"`
	Signal       *KeySignal `per:"add"`
	SignalUpdate per.Open   `per:"add"`
}

// KeySignal is the signal alternative of UserInputIndication: one key.
type KeySignal struct {
	_          struct{}         `per:"ext"`
	SignalType string           `per:"lb=1,ub=1,alpha=signal"`
	Duration   *int             `per:"opt,lb=1,ub=65535"`
	RTP        *per.Unsupported `per:"opt"`
}
