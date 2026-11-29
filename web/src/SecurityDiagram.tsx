import { ArrowDown, ArrowLeftRight, KeyRound, Laptop, LockKeyhole, RadioTower, Shuffle } from "lucide-react";

export type SecurityDiagramKind = "relay" | "handshake";

export function SecurityDiagram({ kind, caption }: { kind: SecurityDiagramKind; caption: string }) {
  return (
    <figure className={`security-diagram security-diagram-${kind}`}>
      {kind === "relay" ? (
        <div className="security-relay-route" role="img" aria-label="The sender and receiver each keep their encryption key. The relay carries encrypted files and has no key.">
          <div className="security-device">
            <Laptop aria-hidden="true" />
            <strong>Sender</strong>
            <span><KeyRound aria-hidden="true" /> Key stays here</span>
          </div>
          <div className="security-connection" aria-hidden="true"><LockKeyhole /><span>Encrypted file</span><ArrowDown /></div>
          <div className="security-device security-relay">
            <RadioTower aria-hidden="true" />
            <strong>Relay</strong>
            <span>No key</span>
          </div>
          <div className="security-connection" aria-hidden="true"><LockKeyhole /><span>Encrypted file</span><ArrowDown /></div>
          <div className="security-device">
            <Laptop aria-hidden="true" />
            <strong>Receiver</strong>
            <span><KeyRound aria-hidden="true" /> Key stays here</span>
          </div>
        </div>
      ) : (
        <div className="security-handshake" role="img" aria-label="Both computers combine the shared code with their own fresh randomness. They exchange handshake messages, then independently derive the same secret key.">
          <div className="security-handshake-peers" aria-hidden="true">
            {["Sender", "Receiver"].map((peer) => (
              <div className="security-device" key={peer}>
                <Laptop />
                <strong>{peer}</strong>
                <span>Shared code</span>
                <span className="security-randomness"><Shuffle /> Fresh randomness</span>
              </div>
            ))}
          </div>
          <div className="security-handshake-messages" aria-hidden="true">
            <ArrowLeftRight />
            <strong>Exchange handshake messages</strong>
            <span>The secret key is never sent.</span>
          </div>
          <div className="security-handshake-keys" aria-hidden="true">
            {["sender", "receiver"].map((peer) => (
              <div key={peer}><KeyRound /><strong>Same secret key</strong><span>Created on this computer</span></div>
            ))}
          </div>
        </div>
      )}
      <figcaption>{caption}</figcaption>
    </figure>
  );
}
