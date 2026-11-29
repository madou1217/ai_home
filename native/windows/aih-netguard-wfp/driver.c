/*
 * aih-netguard WFP callout (prototype).
 *
 * Blocks ALE_AUTH_CONNECT for a set of process IDs supplied by user mode.
 * The user-mode service extends the PID set for the whole process tree and
 * can later add ALE_CONNECT_REDIRECT for transparent proxying.
 *
 * This is a test-signing driver; it is not loaded by the repository build.
 */
/*
 * The WFP layer/sub-layer GUIDs used here are declared with DEFINE_GUID in
 * fwpmk.h. The WDK NuGet import library does not export them, so let
 * guiddef.h emit selectany definitions into this object instead.
 */
#define INITGUID 1

/*
 * Build workaround: the WDK NuGet package's `shared` folder ships no
 * ntdef.h, so the build copies the SDK 16299 ntdef.h from the winsdk-10
 * mirror. That copy predates UTF8_STRING, while the WDK 28000 wdm.h
 * declares RtlInitUTF8String/RtlFreeUTF8String whenever NTDDI_VERSION is
 * at or above WIN10_VB. Pull ntdef.h in first (its include guard then
 * skips inside ntddk.h) and fill in the types wdm.h expects. Remove this
 * block once a complete WDK includes its own ntdef.h.
 */
#include <ntdef.h>
#ifndef AIHNG_UTF8_STRING_TYPES
#define AIHNG_UTF8_STRING_TYPES
typedef STRING UTF8_STRING, *PUTF8_STRING;
typedef const STRING *PCUTF8_STRING;
#endif
#include <ntddk.h>
#include <fwpsk.h>
#include <fwpmk.h>

#define AIHNG_DEVICE_NAME   L"\\Device\\AihNetGuard"
#define AIHNG_SYMLINK_NAME  L"\\DosDevices\\AihNetGuard"
#define AIHNG_MAX_PIDS      512

#define AIHNG_IOCTL_SET_PIDS \
    CTL_CODE(FILE_DEVICE_UNKNOWN, 0x801, METHOD_BUFFERED, FILE_ANY_ACCESS)
#define AIHNG_IOCTL_GET_STATUS \
    CTL_CODE(FILE_DEVICE_UNKNOWN, 0x802, METHOD_BUFFERED, FILE_ANY_ACCESS)
#define AIHNG_IOCTL_ADD_REDIRECT \
    CTL_CODE(FILE_DEVICE_UNKNOWN, 0x804, METHOD_BUFFERED, FILE_ANY_ACCESS)
#define AIHNG_IOCTL_DEL_REDIRECT \
    CTL_CODE(FILE_DEVICE_UNKNOWN, 0x805, METHOD_BUFFERED, FILE_ANY_ACCESS)
#define AIHNG_IOCTL_ADD_PIDS \
    CTL_CODE(FILE_DEVICE_UNKNOWN, 0x806, METHOD_BUFFERED, FILE_ANY_ACCESS)
#define AIHNG_IOCTL_DEL_PIDS \
    CTL_CODE(FILE_DEVICE_UNKNOWN, 0x807, METHOD_BUFFERED, FILE_ANY_ACCESS)

typedef struct _AIHNG_STATUS {
    ULONG Count;
    ULONG Blocked;
    ULONG RemoteType;
    ULONG RemoteAddr;
    ULONG LocalType;
    ULONG LocalAddr;
    ULONG LastPid;
    ULONG RedirectCount;
    ULONG AuthCalls;
    ULONG AuthBlocks;
    ULONG RedirCalls;
    ULONG RedirLoopPermits;
    ULONG Redirected;
    ULONG OwnerHits;
    ULONG OwnerMisses;
    ULONG OwnerRows;
} AIHNG_STATUS;

static const GUID AIHNG_PROVIDER_KEY =
    {0x6f70f0b4, 0xa8d1, 0x4f6d, {0x9b, 0x5e, 0x3a, 0x2c, 0x71, 0x88, 0x0e, 0x11}};
static const GUID AIHNG_SUBLAYER_KEY =
    {0x6f70f0b5, 0xa8d1, 0x4f6d, {0x9b, 0x5e, 0x3a, 0x2c, 0x71, 0x88, 0x0e, 0x11}};
static const GUID AIHNG_CALLOUT_V4_KEY =
    {0x6f70f0b6, 0xa8d1, 0x4f6d, {0x9b, 0x5e, 0x3a, 0x2c, 0x71, 0x88, 0x0e, 0x11}};
static const GUID AIHNG_CALLOUT_V6_KEY =
    {0x6f70f0b7, 0xa8d1, 0x4f6d, {0x9b, 0x5e, 0x3a, 0x2c, 0x71, 0x88, 0x0e, 0x11}};
static const GUID AIHNG_REDIRECT_CALLOUT_V4_KEY =
    {0x6f70f0b8, 0xa8d1, 0x4f6d, {0x9b, 0x5e, 0x3a, 0x2c, 0x71, 0x88, 0x0e, 0x11}};
static const GUID AIHNG_REDIRECT_CALLOUT_V6_KEY =
    {0x6f70f0b9, 0xa8d1, 0x4f6d, {0x9b, 0x5e, 0x3a, 0x2c, 0x71, 0x88, 0x0e, 0x11}};

static PDEVICE_OBJECT g_DeviceObject = NULL;
static HANDLE g_EngineHandle = NULL;
static UINT32 g_CalloutIdV4 = 0;
static UINT32 g_CalloutIdV6 = 0;
static UINT64 g_FilterIdV4 = 0;
static UINT64 g_FilterIdV6 = 0;
static KSPIN_LOCK g_PidLock;
static ULONG g_PidCount = 0;
typedef struct _AIHNG_PID_ENTRY {
    ULONG Pid;
    ULONG Owner;
} AIHNG_PID_ENTRY;
static AIHNG_PID_ENTRY g_Pids[AIHNG_MAX_PIDS];
static volatile LONG g_Blocked = 0;
static volatile ULONG g_DbgRemoteType = 0;
static volatile ULONG g_DbgRemoteAddr = 0;
static volatile ULONG g_DbgLocalType = 0;
static volatile ULONG g_DbgLocalAddr = 0;
static volatile ULONG g_DbgLastPid = 0;
static volatile LONG g_DbgAuthCalls = 0;
static volatile LONG g_DbgAuthBlocks = 0;
static volatile LONG g_DbgRedirCalls = 0;
static volatile LONG g_DbgRedirLoopPermits = 0;
static volatile LONG g_Redirected = 0;
static volatile LONG g_DbgOwnerHits = 0;
static volatile LONG g_DbgOwnerMisses = 0;

#define AIHNG_MAX_OWNERS 32

typedef struct _AIHNG_OWNER_STAT {
    ULONG Owner;
    LONG Blocked;
    LONG Redirected;
} AIHNG_OWNER_STAT;

static AIHNG_OWNER_STAT g_OwnerStats[AIHNG_MAX_OWNERS];
static ULONG g_OwnerCount = 0;
static KSPIN_LOCK g_OwnerLock;
static HANDLE g_RedirectHandle = NULL;
static UINT32 g_RedirectCalloutIdV4 = 0;
static UINT32 g_RedirectCalloutIdV6 = 0;

#define AIHNG_MAX_REDIRECTS 256

typedef struct _AIHNG_REDIRECT_ENTRY {
    ULONG ClientPid;
    ULONG RelayPortV4;
    ULONG RelayPortV6;
    ULONG TargetPid;
} AIHNG_REDIRECT_ENTRY;

static AIHNG_REDIRECT_ENTRY g_Redirects[AIHNG_MAX_REDIRECTS];
static ULONG g_RedirectCount = 0;
static KSPIN_LOCK g_RedirectLock;

typedef struct _AIHNG_REDIRECT_CONTEXT {
    UCHAR Address[16];
    USHORT Port;
    USHORT Family;
} AIHNG_REDIRECT_CONTEXT;

static BOOLEAN
AihngIsProtected(_In_ UINT32 ProcessId)
{
    ULONG index;
    BOOLEAN found = FALSE;
    KIRQL irql;

    KeAcquireSpinLock(&g_PidLock, &irql);
    for (index = 0; index < g_PidCount; index++) {
        if (g_Pids[index].Pid == ProcessId) {
            found = TRUE;
            break;
        }
    }
    KeReleaseSpinLock(&g_PidLock, irql);
    return found;
}

/* Caller holds g_PidLock. */
static VOID
AihngRemoveOwnerLocked(_In_ ULONG Owner)
{
    ULONG index = 0;
    while (index < g_PidCount) {
        if (g_Pids[index].Owner == Owner) {
            g_Pids[index] = g_Pids[g_PidCount - 1];
            g_PidCount--;
        } else {
            index++;
        }
    }
}

/* Caller holds g_OwnerLock. Returns the owner row, creating it if needed. */
static AIHNG_OWNER_STAT *
AihngOwnerStatLocked(_In_ ULONG Owner)
{
    ULONG index;
    for (index = 0; index < g_OwnerCount; index++) {
        if (g_OwnerStats[index].Owner == Owner) {
            return &g_OwnerStats[index];
        }
    }
    if (g_OwnerCount >= AIHNG_MAX_OWNERS) {
        return NULL;
    }
    g_OwnerStats[g_OwnerCount].Owner = Owner;
    g_OwnerStats[g_OwnerCount].Blocked = 0;
    g_OwnerStats[g_OwnerCount].Redirected = 0;
    return &g_OwnerStats[g_OwnerCount++];
}

static VOID
AihngCountBlocked(_In_ ULONG ClientPid)
{
    ULONG owner = 0;
    KIRQL irql;
    ULONG index;

    KeAcquireSpinLock(&g_RedirectLock, &irql);
    for (index = 0; index < g_RedirectCount; index++) {
        if (g_Redirects[index].ClientPid == ClientPid) {
            owner = g_Redirects[index].TargetPid;
            break;
        }
    }
    KeReleaseSpinLock(&g_RedirectLock, irql);
    if (owner == 0) {
        InterlockedIncrement(&g_DbgOwnerMisses);
        return;
    }
    InterlockedIncrement(&g_DbgOwnerHits);
    KeAcquireSpinLock(&g_OwnerLock, &irql);
    {
        AIHNG_OWNER_STAT *stat = AihngOwnerStatLocked(owner);
        if (stat != NULL) {
            InterlockedIncrement(&stat->Blocked);
        }
    }
    KeReleaseSpinLock(&g_OwnerLock, irql);
}

static VOID
AihngCountRedirected(_In_ ULONG Owner)
{
    KIRQL irql;
    if (Owner == 0) {
        return;
    }
    KeAcquireSpinLock(&g_OwnerLock, &irql);
    {
        AIHNG_OWNER_STAT *stat = AihngOwnerStatLocked(Owner);
        if (stat != NULL) {
            InterlockedIncrement(&stat->Redirected);
        }
    }
    KeReleaseSpinLock(&g_OwnerLock, irql);
}

static BOOLEAN
AihngIsLoopbackRemote(_In_ const FWPS_INCOMING_VALUES0 *inFixedValues, _In_ ULONG family)
{
    if (family == 4) {
        const FWPS_INCOMING_VALUE0 *remote =
            &inFixedValues->incomingValue[FWPS_FIELD_ALE_AUTH_CONNECT_V4_IP_REMOTE_ADDRESS];
        const FWPS_INCOMING_VALUE0 *local =
            &inFixedValues->incomingValue[FWPS_FIELD_ALE_AUTH_CONNECT_V4_IP_LOCAL_ADDRESS];
        UINT32 addresses[2] = {0, 0};
        g_DbgRemoteType = remote->value.type;
        g_DbgLocalType = local->value.type;
        if (remote->value.type == FWP_UINT32) {
            addresses[0] = remote->value.uint32;
            g_DbgRemoteAddr = remote->value.uint32;
        }
        if (local->value.type == FWP_UINT32) {
            addresses[1] = local->value.uint32;
            g_DbgLocalAddr = local->value.uint32;
        }
        for (UINT32 index = 0; index < 2; index++) {
            UINT32 address = addresses[index];
            if ((address & 0xFF000000) == 0x7F000000 ||
                (address & 0x000000FF) == 0x0000007F) {
                return TRUE;
            }
        }
        return FALSE;
    }
    if (family == 6) {
        const FWPS_INCOMING_VALUE0 *value =
            &inFixedValues->incomingValue[FWPS_FIELD_ALE_AUTH_CONNECT_V6_IP_REMOTE_ADDRESS];
        if (value->value.type == FWP_BYTE_ARRAY16_TYPE) {
            const UCHAR *bytes = value->value.byteArray16->byteArray16;
            static const UCHAR loopback[16] =
                {0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1};
            if (RtlEqualMemory(bytes, loopback, sizeof(loopback))) {
                return TRUE;
            }
            /* ::ffff:127.0.0.0/8 */
            if (RtlEqualMemory(bytes, "\0\0\0\0\0\0\0\0\0\0\xff\xff\x7f", 13)) {
                return TRUE;
            }
        }
        return FALSE;
    }
    return FALSE;
}

static VOID NTAPI
AihngClassifyConnectCommon(
    _In_ ULONG family,
    _In_ const FWPS_INCOMING_VALUES0 *inFixedValues,
    _In_ const FWPS_INCOMING_METADATA_VALUES0 *inMetaValues,
    _Inout_opt_ void *layerData,
    _In_ const FWPS_FILTER0 *filter,
    _In_ UINT64 flowContext,
    _Inout_ FWPS_CLASSIFY_OUT0 *classifyOut)
{
    KIRQL redirectIrql;
    ULONG index;
    ULONG processId;
    BOOLEAN protectedPid;
    BOOLEAN mapped = FALSE;

    UNREFERENCED_PARAMETER(layerData);
    UNREFERENCED_PARAMETER(filter);
    UNREFERENCED_PARAMETER(flowContext);
    if (classifyOut == NULL || inMetaValues == NULL) {
        return;
    }
    if ((classifyOut->rights & FWPS_RIGHT_ACTION_WRITE) == 0) {
        return;
    }
    processId = (ULONG)inMetaValues->processId;
    protectedPid = AihngIsProtected(processId);
    InterlockedIncrement(&g_DbgAuthCalls);

    KeAcquireSpinLock(&g_RedirectLock, &redirectIrql);
    for (index = 0; index < g_RedirectCount; index++) {
        if (g_Redirects[index].ClientPid == processId) {
            mapped = TRUE;
            break;
        }
    }
    KeReleaseSpinLock(&g_RedirectLock, redirectIrql);

    /* Traffic of anything we do not manage must stay untouched; the redirect
     * layer filter is terminating for every connection, so an unmapped
     * non-protected process has to be explicitly permitted here. */
    if (!protectedPid && !mapped) {
        classifyOut->actionType = FWP_ACTION_PERMIT;
        return;
    }

    if ((inMetaValues->currentMetadataValues & FWPS_METADATA_FIELD_REDIRECT_RECORD_HANDLE) != 0) {
        /* The proxy's outbound connection carries redirect records and is
         * logically still the original app; let it through. */
        classifyOut->actionType = FWP_ACTION_PERMIT;
        return;
    }
    if (!mapped) {
        /* Protected instance whose proxy mapping is not installed yet: fail
         * closed instead of leaking a direct connection. */
        g_DbgLastPid = processId;
        classifyOut->actionType = FWP_ACTION_BLOCK;
        classifyOut->rights &= ~FWPS_RIGHT_ACTION_WRITE;
        InterlockedIncrement(&g_Blocked);
        InterlockedIncrement(&g_DbgAuthBlocks);
        AihngCountBlocked(processId);
        return;
    }
    /* A mapped instance may only reach its own loopback relay (and AIH's
     * local gateway/OAuth callbacks); external destinations never are. */
    if (AihngIsLoopbackRemote(inFixedValues, family)) {
        classifyOut->actionType = FWP_ACTION_PERMIT;
        return;
    }
    g_DbgLastPid = processId;
    classifyOut->actionType = FWP_ACTION_BLOCK;
    classifyOut->rights &= ~FWPS_RIGHT_ACTION_WRITE;
    InterlockedIncrement(&g_Blocked);
    InterlockedIncrement(&g_DbgAuthBlocks);
    AihngCountBlocked(processId);
}

static VOID NTAPI
AihngClassifyConnectV4(
    _In_ const FWPS_INCOMING_VALUES0 *inFixedValues,
    _In_ const FWPS_INCOMING_METADATA_VALUES0 *inMetaValues,
    _Inout_opt_ void *layerData,
    _In_ const FWPS_FILTER0 *filter,
    _In_ UINT64 flowContext,
    _Inout_ FWPS_CLASSIFY_OUT0 *classifyOut)
{
    AihngClassifyConnectCommon(4, inFixedValues, inMetaValues, layerData, filter, flowContext, classifyOut);
}

static VOID NTAPI
AihngClassifyConnectV6(
    _In_ const FWPS_INCOMING_VALUES0 *inFixedValues,
    _In_ const FWPS_INCOMING_METADATA_VALUES0 *inMetaValues,
    _Inout_opt_ void *layerData,
    _In_ const FWPS_FILTER0 *filter,
    _In_ UINT64 flowContext,
    _Inout_ FWPS_CLASSIFY_OUT0 *classifyOut)
{
    AihngClassifyConnectCommon(6, inFixedValues, inMetaValues, layerData, filter, flowContext, classifyOut);
}

static VOID NTAPI
AihngClassifyRedirectCommon(
    _In_ ULONG family,
    _In_ const FWPS_INCOMING_VALUES0 *inFixedValues,
    _In_ const FWPS_INCOMING_METADATA_VALUES0 *inMetaValues,
    _Inout_opt_ void *layerData,
    _In_opt_ const void *classifyContext,
    _In_ const FWPS_FILTER1 *filter,
    _In_ UINT64 flowContext,
    _Inout_ FWPS_CLASSIFY_OUT0 *classifyOut)
{
    UINT64 classifyHandle = 0;
    PVOID writable = NULL;
    NTSTATUS status;
    KIRQL redirectIrql;
    ULONG index;
    ULONG processId;
    BOOLEAN protectedPid;
    BOOLEAN found = FALSE;
    ULONG relayPort = 0;
    ULONG targetPid = 0;

    UNREFERENCED_PARAMETER(layerData);
    UNREFERENCED_PARAMETER(flowContext);
    if (inMetaValues == NULL || filter == NULL) {
        return;
    }
    if (classifyOut != NULL && (classifyOut->rights & FWPS_RIGHT_ACTION_WRITE) == 0) {
        return;
    }
    processId = (ULONG)inMetaValues->processId;
    protectedPid = AihngIsProtected(processId);
    InterlockedIncrement(&g_DbgRedirCalls);

    /* Loopback is pure local plumbing (relay listener, local proxy) and must
     * not be redirected. Inspect the destination directly; the FLAGS
     * condition is not populated at this layer on Win10. */
    {
        const FWPS_INCOMING_VALUE0 *remoteAddress;
        if (family == 4) {
            remoteAddress = &inFixedValues->incomingValue[FWPS_FIELD_ALE_CONNECT_REDIRECT_V4_IP_REMOTE_ADDRESS];
            if (remoteAddress->value.type == FWP_UINT32 &&
                (remoteAddress->value.uint32 & 0xFF000000) == 0x7F000000) {
                classifyOut->actionType = FWP_ACTION_PERMIT;
                InterlockedIncrement(&g_DbgRedirLoopPermits);
                return;
            }
        } else {
            remoteAddress = &inFixedValues->incomingValue[FWPS_FIELD_ALE_CONNECT_REDIRECT_V6_IP_REMOTE_ADDRESS];
            if (remoteAddress->value.type == FWP_BYTE_ARRAY16_TYPE) {
                const UCHAR *bytes = remoteAddress->value.byteArray16->byteArray16;
                static const UCHAR loopback[16] =
                    {0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1};
                if (RtlEqualMemory(bytes, loopback, sizeof(loopback)) ||
                    RtlEqualMemory(bytes, "\0\0\0\0\0\0\0\0\0\0\xff\xff\x7f", 13)) {
                    classifyOut->actionType = FWP_ACTION_PERMIT;
                    InterlockedIncrement(&g_DbgRedirLoopPermits);
                    return;
                }
            }
        }
    }

    /* Only TCP can be redirected; UDP/QUIC must stay with the AUTH layer so a
     * mapped instance fails closed instead of opening a bogus "redirect". */
    {
        const FWPS_INCOMING_VALUE0 *protocol;
        if (family == 4) {
            protocol = &inFixedValues->incomingValue[FWPS_FIELD_ALE_CONNECT_REDIRECT_V4_IP_PROTOCOL];
        } else {
            protocol = &inFixedValues->incomingValue[FWPS_FIELD_ALE_CONNECT_REDIRECT_V6_IP_PROTOCOL];
        }
        if (protocol->value.type != FWP_UINT8 || protocol->value.uint8 != 6) {
            status = FwpsAcquireClassifyHandle0((void *)classifyContext, 0, &classifyHandle);
            if (NT_SUCCESS(status)) {
                status = FwpsAcquireWritableLayerDataPointer0(classifyHandle, filter->filterId, 0, &writable, classifyOut);
                if (NT_SUCCESS(status) && writable != NULL) {
                    FwpsApplyModifiedLayerData0(classifyHandle, writable, 0);
                }
                FwpsReleaseClassifyHandle0(classifyHandle);
            }
            if (classifyOut != NULL) {
                classifyOut->actionType = FWP_ACTION_PERMIT;
            }
            return;
        }
    }

    KeAcquireSpinLock(&g_RedirectLock, &redirectIrql);
    for (index = 0; index < g_RedirectCount; index++) {
        if (g_Redirects[index].ClientPid == processId) {
            relayPort = family == 4 ? g_Redirects[index].RelayPortV4
                                    : g_Redirects[index].RelayPortV6;
            targetPid = g_Redirects[index].TargetPid;
            found = TRUE;
            break;
        }
    }
    KeReleaseSpinLock(&g_RedirectLock, redirectIrql);

    if (found && (relayPort == 0 || targetPid == 0)) {
        found = FALSE;
    }
    if (found) {
        void *redirectContext = NULL;
        if ((inMetaValues->currentMetadataValues & FWPS_METADATA_FIELD_REDIRECT_RECORD_HANDLE) != 0) {
            FWPS_CONNECTION_REDIRECT_STATE state = FwpsQueryConnectionRedirectState0(
                inMetaValues->redirectRecords, g_RedirectHandle, &redirectContext);
            if (state == FWPS_CONNECTION_REDIRECTED_BY_SELF ||
                state == FWPS_CONNECTION_PREVIOUSLY_REDIRECTED_BY_SELF) {
                if (classifyOut != NULL) {
                    classifyOut->actionType = FWP_ACTION_PERMIT;
                }
                return;
            }
        }
    }

    if (!found && !protectedPid) {
        /* Unmanaged process: a redirect-layer terminating callout must still
         * apply the (unmodified) layer data; a bare PERMIT leaves WFP with an
         * invalid connection request. */
        status = FwpsAcquireClassifyHandle0((void *)classifyContext, 0, &classifyHandle);
        if (NT_SUCCESS(status)) {
            status = FwpsAcquireWritableLayerDataPointer0(classifyHandle, filter->filterId, 0, &writable, classifyOut);
            if (NT_SUCCESS(status) && writable != NULL) {
                FwpsApplyModifiedLayerData0(classifyHandle, writable, 0);
            }
            FwpsReleaseClassifyHandle0(classifyHandle);
        }
        if (classifyOut != NULL) {
            classifyOut->actionType = FWP_ACTION_PERMIT;
        }
        return;
    }
    if (!found) {
        /* Protected but not mapped to a relay: fail closed. */
        if (classifyOut != NULL) {
            classifyOut->actionType = FWP_ACTION_BLOCK;
            classifyOut->rights &= ~FWPS_RIGHT_ACTION_WRITE;
        }
        return;
    }

    status = FwpsAcquireClassifyHandle0((void *)classifyContext, 0, &classifyHandle);
    if (!NT_SUCCESS(status)) {
        classifyOut->actionType = FWP_ACTION_BLOCK;
        classifyOut->rights &= ~FWPS_RIGHT_ACTION_WRITE;
        return;
    }
    status = FwpsAcquireWritableLayerDataPointer0(classifyHandle, filter->filterId, 0, &writable, classifyOut);
    if (NT_SUCCESS(status) && writable != NULL) {
        FWPS_CONNECT_REQUEST0 *request = (FWPS_CONNECT_REQUEST0 *)writable;
        AIHNG_REDIRECT_CONTEXT *context = (AIHNG_REDIRECT_CONTEXT *)ExAllocatePoolWithTag(
            NonPagedPool, sizeof(AIHNG_REDIRECT_CONTEXT), 'gniA');
        if (context != NULL) {
            const FWPS_INCOMING_VALUE0 *remote;
            const FWPS_INCOMING_VALUE0 *remotePort;
            if (family == 4) {
                remote = &inFixedValues->incomingValue[FWPS_FIELD_ALE_CONNECT_REDIRECT_V4_IP_REMOTE_ADDRESS];
                remotePort = &inFixedValues->incomingValue[FWPS_FIELD_ALE_CONNECT_REDIRECT_V4_IP_REMOTE_PORT];
            } else {
                remote = &inFixedValues->incomingValue[FWPS_FIELD_ALE_CONNECT_REDIRECT_V6_IP_REMOTE_ADDRESS];
                remotePort = &inFixedValues->incomingValue[FWPS_FIELD_ALE_CONNECT_REDIRECT_V6_IP_REMOTE_PORT];
            }
            context->Family = (USHORT)family;
            context->Port = remotePort->value.type == FWP_UINT16 ? remotePort->value.uint16 : 0;
            RtlZeroMemory(context->Address, sizeof(context->Address));
            if (family == 4 && remote->value.type == FWP_UINT32) {
                RtlCopyMemory(&context->Address[12], &remote->value.uint32, 4);
            } else if (family == 6 && remote->value.type == FWP_BYTE_ARRAY16_TYPE) {
                RtlCopyMemory(context->Address, remote->value.byteArray16->byteArray16, 16);
            }
            request->localRedirectContext = context;
            request->localRedirectContextSize = sizeof(AIHNG_REDIRECT_CONTEXT);
        }
        request->localRedirectHandle = g_RedirectHandle;
        request->localRedirectTargetPID = targetPid;
        if (family == 4) {
            SOCKADDR_IN *localAddress = (SOCKADDR_IN *)&request->localAddressAndPort;
            SOCKADDR_IN *remoteAddress = (SOCKADDR_IN *)&request->remoteAddressAndPort;
            RtlZeroMemory(&request->remoteAddressAndPort, sizeof(request->remoteAddressAndPort));
            remoteAddress->sin_family = AF_INET;
            remoteAddress->sin_port = RtlUshortByteSwap((USHORT)relayPort);
            if (localAddress->sin_family == AF_INET && localAddress->sin_addr.s_addr != 0) {
                remoteAddress->sin_addr.s_addr = localAddress->sin_addr.s_addr;
            } else {
                remoteAddress->sin_addr.s_addr = RtlUlongByteSwap(0x7F000001);
            }
        } else {
            SOCKADDR_IN6 *remoteAddress6 = (SOCKADDR_IN6 *)&request->remoteAddressAndPort;
            RtlZeroMemory(&request->remoteAddressAndPort, sizeof(request->remoteAddressAndPort));
            remoteAddress6->sin6_family = AF_INET6;
            remoteAddress6->sin6_port = RtlUshortByteSwap((USHORT)relayPort);
            remoteAddress6->sin6_addr.u.Byte[15] = 1; /* ::1 */
        }
        FwpsApplyModifiedLayerData0(classifyHandle, writable, 0);
        if (classifyOut != NULL) {
            classifyOut->actionType = FWP_ACTION_PERMIT;
        }
        InterlockedIncrement(&g_Blocked);
        InterlockedIncrement(&g_Redirected);
        AihngCountRedirected(targetPid);
    } else if (classifyOut != NULL) {
        classifyOut->actionType = FWP_ACTION_PERMIT;
    }
    FwpsReleaseClassifyHandle0(classifyHandle);
}

static VOID NTAPI
AihngClassifyRedirectV4(
    _In_ const FWPS_INCOMING_VALUES0 *inFixedValues,
    _In_ const FWPS_INCOMING_METADATA_VALUES0 *inMetaValues,
    _Inout_opt_ void *layerData,
    _In_opt_ const void *classifyContext,
    _In_ const FWPS_FILTER1 *filter,
    _In_ UINT64 flowContext,
    _Inout_ FWPS_CLASSIFY_OUT0 *classifyOut)
{
    AihngClassifyRedirectCommon(4, inFixedValues, inMetaValues, layerData, classifyContext, filter, flowContext, classifyOut);
}

static VOID NTAPI
AihngClassifyRedirectV6(
    _In_ const FWPS_INCOMING_VALUES0 *inFixedValues,
    _In_ const FWPS_INCOMING_METADATA_VALUES0 *inMetaValues,
    _Inout_opt_ void *layerData,
    _In_opt_ const void *classifyContext,
    _In_ const FWPS_FILTER1 *filter,
    _In_ UINT64 flowContext,
    _Inout_ FWPS_CLASSIFY_OUT0 *classifyOut)
{
    AihngClassifyRedirectCommon(6, inFixedValues, inMetaValues, layerData, classifyContext, filter, flowContext, classifyOut);
}

static NTSTATUS NTAPI
AihngNotify(
    _In_ FWPS_CALLOUT_NOTIFY_TYPE notifyType,
    _In_ const GUID *filterKey,
    _Inout_ FWPS_FILTER0 *filter)
{
    UNREFERENCED_PARAMETER(notifyType);
    UNREFERENCED_PARAMETER(filterKey);
    UNREFERENCED_PARAMETER(filter);
    return STATUS_SUCCESS;
}

static NTSTATUS
AihngRegisterWfp(_In_ PDEVICE_OBJECT DeviceObject)
{
    FWPM_SESSION0 session;
    FWPM_PROVIDER0 provider;
    FWPM_SUBLAYER0 sublayer;
    FWPS_CALLOUT0 calloutV4;
    FWPS_CALLOUT0 calloutV6;
    FWPM_CALLOUT0 calloutEntry;
    FWPM_FILTER0 filter;
    NTSTATUS status;

    RtlZeroMemory(&session, sizeof(session));
    session.flags = FWPM_SESSION_FLAG_DYNAMIC;
    status = FwpmEngineOpen0(NULL, RPC_C_AUTHN_WINNT, NULL, &session, &g_EngineHandle);
    if (!NT_SUCCESS(status)) {
        return status;
    }

    RtlZeroMemory(&provider, sizeof(provider));
    provider.providerKey = AIHNG_PROVIDER_KEY;
    provider.displayData.name = L"AIH NetGuard";
    provider.displayData.description = L"AIH per-instance network guard";
    status = FwpmProviderAdd0(g_EngineHandle, &provider, NULL);
    if (!NT_SUCCESS(status) && status != STATUS_FWP_ALREADY_EXISTS) {
        return status;
    }

    RtlZeroMemory(&sublayer, sizeof(sublayer));
    sublayer.subLayerKey = AIHNG_SUBLAYER_KEY;
    sublayer.displayData.name = L"AIH NetGuard Sublayer";
    sublayer.weight = 0x100;
    status = FwpmSubLayerAdd0(g_EngineHandle, &sublayer, NULL);
    if (!NT_SUCCESS(status) && status != STATUS_FWP_ALREADY_EXISTS) {
        return status;
    }

    status = FwpsRedirectHandleCreate0(&AIHNG_PROVIDER_KEY, 0, &g_RedirectHandle);
    if (!NT_SUCCESS(status)) {
        return status;
    }

    RtlZeroMemory(&calloutV4, sizeof(calloutV4));
    calloutV4.calloutKey = AIHNG_CALLOUT_V4_KEY;
    calloutV4.classifyFn = AihngClassifyConnectV4;
    calloutV4.notifyFn = AihngNotify;
    status = FwpsCalloutRegister0(DeviceObject, &calloutV4, &g_CalloutIdV4);
    if (!NT_SUCCESS(status)) {
        return status;
    }
    RtlZeroMemory(&calloutV6, sizeof(calloutV6));
    calloutV6.calloutKey = AIHNG_CALLOUT_V6_KEY;
    calloutV6.classifyFn = AihngClassifyConnectV6;
    calloutV6.notifyFn = AihngNotify;
    status = FwpsCalloutRegister0(DeviceObject, &calloutV6, &g_CalloutIdV6);
    if (!NT_SUCCESS(status)) {
        return status;
    }

    {
        FWPS_CALLOUT1 redirectCallout;
        RtlZeroMemory(&redirectCallout, sizeof(redirectCallout));
        redirectCallout.calloutKey = AIHNG_REDIRECT_CALLOUT_V4_KEY;
        redirectCallout.classifyFn = AihngClassifyRedirectV4;
        redirectCallout.notifyFn = AihngNotify;
        status = FwpsCalloutRegister1(DeviceObject, &redirectCallout, &g_RedirectCalloutIdV4);
        if (!NT_SUCCESS(status)) {
            return status;
        }
        RtlZeroMemory(&redirectCallout, sizeof(redirectCallout));
        redirectCallout.calloutKey = AIHNG_REDIRECT_CALLOUT_V6_KEY;
        redirectCallout.classifyFn = AihngClassifyRedirectV6;
        redirectCallout.notifyFn = AihngNotify;
        status = FwpsCalloutRegister1(DeviceObject, &redirectCallout, &g_RedirectCalloutIdV6);
        if (!NT_SUCCESS(status)) {
            return status;
        }
    }

    RtlZeroMemory(&calloutEntry, sizeof(calloutEntry));
    calloutEntry.calloutKey = AIHNG_CALLOUT_V4_KEY;
    calloutEntry.displayData.name = L"AIH NetGuard Connect V4";
    calloutEntry.providerKey = (GUID *)&AIHNG_PROVIDER_KEY;
    calloutEntry.applicableLayer = FWPM_LAYER_ALE_AUTH_CONNECT_V4;
    status = FwpmCalloutAdd0(g_EngineHandle, &calloutEntry, NULL, NULL);
    if (!NT_SUCCESS(status) && status != STATUS_FWP_ALREADY_EXISTS) {
        return status;
    }
    calloutEntry.calloutKey = AIHNG_CALLOUT_V6_KEY;
    calloutEntry.displayData.name = L"AIH NetGuard Connect V6";
    calloutEntry.applicableLayer = FWPM_LAYER_ALE_AUTH_CONNECT_V6;
    status = FwpmCalloutAdd0(g_EngineHandle, &calloutEntry, NULL, NULL);
    if (!NT_SUCCESS(status) && status != STATUS_FWP_ALREADY_EXISTS) {
        return status;
    }
    calloutEntry.calloutKey = AIHNG_REDIRECT_CALLOUT_V4_KEY;
    calloutEntry.displayData.name = L"AIH NetGuard Redirect V4";
    calloutEntry.applicableLayer = FWPM_LAYER_ALE_CONNECT_REDIRECT_V4;
    status = FwpmCalloutAdd0(g_EngineHandle, &calloutEntry, NULL, NULL);
    if (!NT_SUCCESS(status) && status != STATUS_FWP_ALREADY_EXISTS) {
        return status;
    }
    calloutEntry.calloutKey = AIHNG_REDIRECT_CALLOUT_V6_KEY;
    calloutEntry.displayData.name = L"AIH NetGuard Redirect V6";
    calloutEntry.applicableLayer = FWPM_LAYER_ALE_CONNECT_REDIRECT_V6;
    status = FwpmCalloutAdd0(g_EngineHandle, &calloutEntry, NULL, NULL);
    if (!NT_SUCCESS(status) && status != STATUS_FWP_ALREADY_EXISTS) {
        return status;
    }

    RtlZeroMemory(&filter, sizeof(filter));
    filter.layerKey = FWPM_LAYER_ALE_AUTH_CONNECT_V4;
    filter.displayData.name = L"AIH NetGuard Filter V4";
    filter.action.type = FWP_ACTION_CALLOUT_TERMINATING;
    filter.action.calloutKey = AIHNG_CALLOUT_V4_KEY;
    filter.subLayerKey = AIHNG_SUBLAYER_KEY;
    filter.weight.type = FWP_UINT8;
    filter.weight.uint8 = 1;
    filter.providerKey = (GUID *)&AIHNG_PROVIDER_KEY;
    status = FwpmFilterAdd0(g_EngineHandle, &filter, NULL, &g_FilterIdV4);
    if (!NT_SUCCESS(status)) {
        return status;
    }
    filter.layerKey = FWPM_LAYER_ALE_AUTH_CONNECT_V6;
    filter.displayData.name = L"AIH NetGuard Filter V6";
    filter.action.calloutKey = AIHNG_CALLOUT_V6_KEY;
    status = FwpmFilterAdd0(g_EngineHandle, &filter, NULL, &g_FilterIdV6);
    if (!NT_SUCCESS(status)) {
        return status;
    }

    filter.numFilterConditions = 0;
    filter.filterCondition = NULL;
    filter.layerKey = FWPM_LAYER_ALE_CONNECT_REDIRECT_V4;
    filter.displayData.name = L"AIH NetGuard Redirect Filter V4";
    filter.action.type = FWP_ACTION_CALLOUT_TERMINATING;
    filter.action.calloutKey = AIHNG_REDIRECT_CALLOUT_V4_KEY;
    filter.subLayerKey = AIHNG_SUBLAYER_KEY;
    filter.weight.type = FWP_UINT8;
    filter.weight.uint8 = 15;
    status = FwpmFilterAdd0(g_EngineHandle, &filter, NULL, NULL);
    if (!NT_SUCCESS(status)) {
        return status;
    }
    filter.layerKey = FWPM_LAYER_ALE_CONNECT_REDIRECT_V6;
    filter.displayData.name = L"AIH NetGuard Redirect Filter V6";
    filter.action.calloutKey = AIHNG_REDIRECT_CALLOUT_V6_KEY;
    status = FwpmFilterAdd0(g_EngineHandle, &filter, NULL, NULL);
    if (!NT_SUCCESS(status)) {
        return status;
    }

    /* Loopback traffic does not reach ALE callouts, but a terminating
     * callout filter attached to it makes WFP fail the connect with EACCES.
     * Higher-weight permit filters matching the loopback destination are the
     * only reliable exemption, so match the address itself (the FLAGS
     * condition is not populated at these layers on Win10). */
    {
        FWPM_FILTER0 permit;
        FWPM_FILTER_CONDITION0 condition;
        static FWP_V4_ADDR_AND_MASK loopbackV4 = {0x7F000000, 0xFF000000};
        static UCHAR loopbackV6[16] =
            {0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1};

        RtlZeroMemory(&permit, sizeof(permit));
        RtlZeroMemory(&condition, sizeof(condition));
        permit.action.type = FWP_ACTION_PERMIT;
        permit.subLayerKey = AIHNG_SUBLAYER_KEY;
        permit.weight.type = FWP_UINT8;
        permit.weight.uint8 = 10;
        permit.filterCondition = &condition;
        permit.numFilterConditions = 1;

        condition.fieldKey = FWPM_CONDITION_IP_REMOTE_ADDRESS;
        condition.matchType = FWP_MATCH_EQUAL;
        condition.conditionValue.type = FWP_V4_ADDR_MASK;
        condition.conditionValue.v4AddrMask = &loopbackV4;
        permit.displayData.name = L"AIH NetGuard Loopback Permit V4";
        permit.layerKey = FWPM_LAYER_ALE_AUTH_CONNECT_V4;
        status = FwpmFilterAdd0(g_EngineHandle, &permit, NULL, NULL);
        if (!NT_SUCCESS(status)) {
            return status;
        }

        condition.conditionValue.type = FWP_BYTE_ARRAY16_TYPE;
        condition.conditionValue.byteArray16 = (FWP_BYTE_ARRAY16 *)loopbackV6;
        permit.displayData.name = L"AIH NetGuard Loopback Permit V6";
        permit.layerKey = FWPM_LAYER_ALE_AUTH_CONNECT_V6;
        status = FwpmFilterAdd0(g_EngineHandle, &permit, NULL, NULL);
        if (!NT_SUCCESS(status)) {
            return status;
        }

    }
    return STATUS_SUCCESS;
}

static VOID
AihngUnregisterWfp(void)
{
    /* Unregister callouts before destroying the redirect handle they use. */
    if (g_RedirectCalloutIdV4 != 0) {
        FwpsCalloutUnregisterById0(g_RedirectCalloutIdV4);
        g_RedirectCalloutIdV4 = 0;
    }
    if (g_RedirectCalloutIdV6 != 0) {
        FwpsCalloutUnregisterById0(g_RedirectCalloutIdV6);
        g_RedirectCalloutIdV6 = 0;
    }
    if (g_RedirectHandle != NULL) {
        FwpsRedirectHandleDestroy0(g_RedirectHandle);
        g_RedirectHandle = NULL;
    }
    if (g_CalloutIdV4 != 0) {
        FwpsCalloutUnregisterById0(g_CalloutIdV4);
        g_CalloutIdV4 = 0;
    }
    if (g_CalloutIdV6 != 0) {
        FwpsCalloutUnregisterById0(g_CalloutIdV6);
        g_CalloutIdV6 = 0;
    }
    if (g_EngineHandle != NULL) {
        if (g_FilterIdV4 != 0) {
            FwpmFilterDeleteById0(g_EngineHandle, g_FilterIdV4);
        }
        if (g_FilterIdV6 != 0) {
            FwpmFilterDeleteById0(g_EngineHandle, g_FilterIdV6);
        }
        FwpmEngineClose0(g_EngineHandle);
        g_EngineHandle = NULL;
    }
}

static NTSTATUS
AihngDeviceControl(_In_ PDEVICE_OBJECT DeviceObject, _Inout_ PIRP Irp)
{
    PIO_STACK_LOCATION stack;
    NTSTATUS status = STATUS_SUCCESS;
    ULONG information = 0;
    ULONG inputLength;
    ULONG outputLength;
    ULONG code;

    UNREFERENCED_PARAMETER(DeviceObject);
    stack = IoGetCurrentIrpStackLocation(Irp);
    inputLength = stack->Parameters.DeviceIoControl.InputBufferLength;
    outputLength = stack->Parameters.DeviceIoControl.OutputBufferLength;
    code = stack->Parameters.DeviceIoControl.IoControlCode;

    switch (code) {
    case AIHNG_IOCTL_SET_PIDS:
    case AIHNG_IOCTL_ADD_PIDS:
        if (inputLength < 2 * sizeof(ULONG)) {
            status = STATUS_BUFFER_TOO_SMALL;
            break;
        }
        {
            ULONG owner;
            ULONG count;
            ULONG *values;
            ULONG available;
            KIRQL irql;
            ULONG i;
            if (code == AIHNG_IOCTL_ADD_PIDS) {
                owner = *(ULONG *)Irp->AssociatedIrp.SystemBuffer;
                count = *((ULONG *)Irp->AssociatedIrp.SystemBuffer + 1);
                values = (ULONG *)Irp->AssociatedIrp.SystemBuffer + 2;
                available = (inputLength - 2 * sizeof(ULONG)) / sizeof(ULONG);
            } else {
                owner = 0;
                count = *(ULONG *)Irp->AssociatedIrp.SystemBuffer;
                values = (ULONG *)Irp->AssociatedIrp.SystemBuffer + 1;
                available = (inputLength - sizeof(ULONG)) / sizeof(ULONG);
            }
            if (count > available) {
                status = STATUS_INVALID_BUFFER_SIZE;
                break;
            }
            KeAcquireSpinLock(&g_PidLock, &irql);
            if (code == AIHNG_IOCTL_ADD_PIDS) {
                AihngRemoveOwnerLocked(owner);
            }
            for (i = 0; i < count && g_PidCount < AIHNG_MAX_PIDS; i++) {
                g_Pids[g_PidCount].Pid = values[i];
                g_Pids[g_PidCount].Owner = owner;
                g_PidCount++;
            }
            KeReleaseSpinLock(&g_PidLock, irql);
            information = sizeof(ULONG);
        }
        break;
    case AIHNG_IOCTL_DEL_PIDS:
        if (inputLength < sizeof(ULONG)) {
            status = STATUS_BUFFER_TOO_SMALL;
            break;
        }
        {
            ULONG owner = *(ULONG *)Irp->AssociatedIrp.SystemBuffer;
            KIRQL irql;
            KeAcquireSpinLock(&g_PidLock, &irql);
            AihngRemoveOwnerLocked(owner);
            KeReleaseSpinLock(&g_PidLock, irql);
            information = sizeof(ULONG);
        }
        break;
    case AIHNG_IOCTL_ADD_REDIRECT:
        if (inputLength < sizeof(ULONG)) {
            status = STATUS_BUFFER_TOO_SMALL;
            break;
        }
        {
            ULONG count = *(ULONG *)Irp->AssociatedIrp.SystemBuffer;
            AIHNG_REDIRECT_ENTRY *entries = (AIHNG_REDIRECT_ENTRY *)((ULONG *)Irp->AssociatedIrp.SystemBuffer + 1);
            ULONG available = (inputLength - sizeof(ULONG)) / sizeof(AIHNG_REDIRECT_ENTRY);
            KIRQL irql;
            ULONG i;
            if (count > available) { status = STATUS_INVALID_BUFFER_SIZE; break; }
            KeAcquireSpinLock(&g_RedirectLock, &irql);
            for (i = 0; i < count && g_RedirectCount < AIHNG_MAX_REDIRECTS; i++) {
                ULONG j;
                BOOLEAN replaced = FALSE;
                for (j = 0; j < g_RedirectCount; j++) {
                    if (g_Redirects[j].ClientPid == entries[i].ClientPid) {
                        g_Redirects[j] = entries[i];
                        replaced = TRUE;
                        break;
                    }
                }
                if (!replaced) g_Redirects[g_RedirectCount++] = entries[i];
            }
            KeReleaseSpinLock(&g_RedirectLock, irql);
            information = sizeof(ULONG);
        }
        break;
    case AIHNG_IOCTL_DEL_REDIRECT:
        if (inputLength < sizeof(ULONG)) { status = STATUS_BUFFER_TOO_SMALL; break; }
        {
            ULONG count = *(ULONG *)Irp->AssociatedIrp.SystemBuffer;
            ULONG *pids = (ULONG *)Irp->AssociatedIrp.SystemBuffer + 1;
            ULONG available = (inputLength - sizeof(ULONG)) / sizeof(ULONG);
            KIRQL irql;
            ULONG i;
            if (count > available) { status = STATUS_INVALID_BUFFER_SIZE; break; }
            KeAcquireSpinLock(&g_RedirectLock, &irql);
            for (i = 0; i < count; i++) {
                ULONG j = 0;
                while (j < g_RedirectCount) {
                    if (g_Redirects[j].ClientPid == pids[i]) {
                        g_Redirects[j] = g_Redirects[g_RedirectCount - 1];
                        g_RedirectCount--;
                    } else j++;
                }
            }
            KeReleaseSpinLock(&g_RedirectLock, irql);
            information = sizeof(ULONG);
        }
        break;
    case AIHNG_IOCTL_GET_STATUS:
        if (outputLength < sizeof(AIHNG_STATUS)) {
            status = STATUS_BUFFER_TOO_SMALL;
            break;
        }
        {
            AIHNG_STATUS *result = (AIHNG_STATUS *)Irp->AssociatedIrp.SystemBuffer;
            ULONG requestedOwner = inputLength >= sizeof(ULONG) ? *(ULONG *)Irp->AssociatedIrp.SystemBuffer : 0;
            LONG ownerBlocked = 0;
            LONG ownerRedirected = 0;
            KIRQL irql;
            if (requestedOwner != 0) {
                ULONG index;
                KeAcquireSpinLock(&g_OwnerLock, &irql);
                for (index = 0; index < g_OwnerCount; index++) {
                    if (g_OwnerStats[index].Owner == requestedOwner) {
                        ownerBlocked = g_OwnerStats[index].Blocked;
                        ownerRedirected = g_OwnerStats[index].Redirected;
                        break;
                    }
                }
                KeReleaseSpinLock(&g_OwnerLock, irql);
            }
            KeAcquireSpinLock(&g_PidLock, &irql);
            result->Count = g_PidCount;
            KeReleaseSpinLock(&g_PidLock, irql);
            result->Blocked = requestedOwner != 0 ? (ULONG)ownerBlocked
                                                  : (ULONG)InterlockedCompareExchange(&g_Blocked, 0, 0);
            result->Redirected = requestedOwner != 0 ? (ULONG)ownerRedirected
                                                     : (ULONG)InterlockedCompareExchange(&g_Redirected, 0, 0);
            result->OwnerHits = (ULONG)InterlockedCompareExchange(&g_DbgOwnerHits, 0, 0);
            result->OwnerMisses = (ULONG)InterlockedCompareExchange(&g_DbgOwnerMisses, 0, 0);
            result->OwnerRows = g_OwnerCount;
            result->RemoteType = g_DbgRemoteType;
            result->RemoteAddr = g_DbgRemoteAddr;
            result->LocalType = g_DbgLocalType;
            result->LocalAddr = g_DbgLocalAddr;
            result->LastPid = g_DbgLastPid;
            result->RedirectCount = g_RedirectCount;
            result->AuthCalls = (ULONG)InterlockedCompareExchange(&g_DbgAuthCalls, 0, 0);
            result->AuthBlocks = (ULONG)InterlockedCompareExchange(&g_DbgAuthBlocks, 0, 0);
            result->RedirCalls = (ULONG)InterlockedCompareExchange(&g_DbgRedirCalls, 0, 0);
            result->RedirLoopPermits = (ULONG)InterlockedCompareExchange(&g_DbgRedirLoopPermits, 0, 0);
            information = sizeof(AIHNG_STATUS);
        }
        break;
    default:
        status = STATUS_INVALID_DEVICE_REQUEST;
        break;
    }

    Irp->IoStatus.Status = status;
    Irp->IoStatus.Information = information;
    IoCompleteRequest(Irp, IO_NO_INCREMENT);
    return status;
}

static NTSTATUS
AihngCreateClose(_In_ PDEVICE_OBJECT DeviceObject, _Inout_ PIRP Irp)
{
    UNREFERENCED_PARAMETER(DeviceObject);
    Irp->IoStatus.Status = STATUS_SUCCESS;
    Irp->IoStatus.Information = 0;
    IoCompleteRequest(Irp, IO_NO_INCREMENT);
    return STATUS_SUCCESS;
}

/* Kernel-side cleanup: a PID that is gone must never keep a protection or a
 * redirect entry, otherwise PID reuse would inherit them during the user-mode
 * prune window. */
static VOID
AihngProcessNotify(
    _In_ PEPROCESS Process,
    _In_ HANDLE ProcessId,
    _In_opt_ PPS_CREATE_NOTIFY_INFO CreateInfo)
{
    ULONG pid = (ULONG)(ULONG_PTR)ProcessId;
    KIRQL irql;
    ULONG index;

    UNREFERENCED_PARAMETER(Process);
    if (CreateInfo != NULL) {
        return;
    }

    KeAcquireSpinLock(&g_PidLock, &irql);
    index = 0;
    while (index < g_PidCount) {
        if (g_Pids[index].Pid == pid) {
            g_Pids[index] = g_Pids[g_PidCount - 1];
            g_PidCount--;
        } else {
            index++;
        }
    }
    /* A guard/serve process that exits owns its protected set and redirect
     * mappings; drop them even though the protected PIDs themselves are
     * still alive. */
    AihngRemoveOwnerLocked(pid);
    KeReleaseSpinLock(&g_PidLock, irql);

    KeAcquireSpinLock(&g_RedirectLock, &irql);
    index = 0;
    while (index < g_RedirectCount) {
        if (g_Redirects[index].ClientPid == pid || g_Redirects[index].TargetPid == pid) {
            g_Redirects[index] = g_Redirects[g_RedirectCount - 1];
            g_RedirectCount--;
        } else {
            index++;
        }
    }
    KeReleaseSpinLock(&g_RedirectLock, irql);

    KeAcquireSpinLock(&g_OwnerLock, &irql);
    index = 0;
    while (index < g_OwnerCount) {
        if (g_OwnerStats[index].Owner == pid) {
            g_OwnerStats[index] = g_OwnerStats[g_OwnerCount - 1];
            g_OwnerCount--;
        } else {
            index++;
        }
    }
    KeReleaseSpinLock(&g_OwnerLock, irql);
}

static VOID
AihngUnload(_In_ PDRIVER_OBJECT DriverObject)
{
    UNICODE_STRING symlink;
    UNREFERENCED_PARAMETER(DriverObject);
    PsSetCreateProcessNotifyRoutineEx(AihngProcessNotify, TRUE);
    AihngUnregisterWfp();
    RtlInitUnicodeString(&symlink, AIHNG_SYMLINK_NAME);
    IoDeleteSymbolicLink(&symlink);
    if (g_DeviceObject != NULL) {
        IoDeleteDevice(g_DeviceObject);
        g_DeviceObject = NULL;
    }
}

NTSTATUS
DriverEntry(_In_ PDRIVER_OBJECT DriverObject, _In_ PUNICODE_STRING RegistryPath)
{
    UNICODE_STRING deviceName;
    UNICODE_STRING symlink;
    NTSTATUS status;

    UNREFERENCED_PARAMETER(RegistryPath);
    KeInitializeSpinLock(&g_PidLock);
    KeInitializeSpinLock(&g_RedirectLock);
    KeInitializeSpinLock(&g_OwnerLock);

    RtlInitUnicodeString(&deviceName, AIHNG_DEVICE_NAME);
    status = IoCreateDevice(DriverObject, 0, &deviceName, FILE_DEVICE_UNKNOWN,
                            FILE_DEVICE_SECURE_OPEN, FALSE, &g_DeviceObject);
    if (!NT_SUCCESS(status)) {
        return status;
    }
    RtlInitUnicodeString(&symlink, AIHNG_SYMLINK_NAME);
    status = IoCreateSymbolicLink(&symlink, &deviceName);
    if (!NT_SUCCESS(status)) {
        IoDeleteDevice(g_DeviceObject);
        g_DeviceObject = NULL;
        return status;
    }

    DriverObject->MajorFunction[IRP_MJ_CREATE] = AihngCreateClose;
    DriverObject->MajorFunction[IRP_MJ_CLOSE] = AihngCreateClose;
    DriverObject->MajorFunction[IRP_MJ_DEVICE_CONTROL] = AihngDeviceControl;
    DriverObject->DriverUnload = AihngUnload;

    status = PsSetCreateProcessNotifyRoutineEx(AihngProcessNotify, FALSE);
    if (!NT_SUCCESS(status)) {
        AihngUnload(DriverObject);
        return status;
    }

    status = AihngRegisterWfp(g_DeviceObject);
    if (!NT_SUCCESS(status)) {
        AihngUnload(DriverObject);
        return status;
    }
    return STATUS_SUCCESS;
}
