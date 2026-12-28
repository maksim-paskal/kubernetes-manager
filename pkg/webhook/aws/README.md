# Scaledown all databases and instances in the account

To reduce monthly bill, this module can scale down AWS RDS and EC2 instances that linked to kubernetes namespace with evening namespace scaledown process.

Add to you kubernetes-manager config:

```yaml
webhooks: 
- provider: aws
  config:
    accesskeyid: accesskeyid
    accesssecretkey: accesssecretkey
    region: us-east-1
  namespace: some-namespace
  cluster: some-cluster
```

this will scale down (and scale up) all databases and instances in the account with tags

```yaml
kubernetes-manager/cluster: some-cluster
kubernetes-manager/namespace: some-namespace
```

## Start retries

AWS can have no free capacity for the instance class in the availability zone
(`InsufficientDBInstanceCapacity` for RDS, `InsufficientInstanceCapacity` for EC2) and databases can be still stopping
after the namespace pause. On `start` event the module retries every 20 seconds (up to 4 minutes) and stops retries
if the namespace was paused in the meantime (all deployments and statefulsets have zero replicas on two checks in a row). If instances and databases are not started, event `start-failed` is sent
to other webhooks.

