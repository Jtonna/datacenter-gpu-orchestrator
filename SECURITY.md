# Security

## Security model

- Potluck has **no authentication**. Anyone who can reach the scheduler's port (`3122`) can send requests, change the configuration and load or unload models.
- The node ports (`50060` for the agent, `50052` for the RPC worker) accept work from the scheduler without a check, and the model share is a read-only NFS export.
- Run Potluck only on a network you trust, and limit those ports to the Potluck host and its nodes with a firewall.

## Reporting a vulnerability

Report it privately through GitHub's "Report a vulnerability" button on the repository's Security tab. Do not open a public issue. Say what is affected, how to reproduce it and the impact you expect.
