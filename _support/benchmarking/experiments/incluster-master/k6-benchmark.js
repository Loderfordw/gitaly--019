import { Client, Stream, StatusOK } from 'k6/net/grpc'
import encoding from 'k6/encoding'
import crypto from 'k6/crypto'
import { check } from 'k6'
import exec from 'k6/x/exec'



// Env vars (set on the Job/container, inherited via the entrypoint):
//   GITALY_ADDRESS    - host:port of the Gitaly Service
//   GITALY_PROTO_DIR  - dir of gitaly .proto files (baked at /src/gitaly/proto)
//   RUN_NAME          - unique identifier for this run
//   WORKLOAD_DURATION - k6 duration string (e.g. "120s")
const gitalyAddress = __ENV.GITALY_ADDRESS
const gitalyProtoDir = __ENV.GITALY_PROTO_DIR
const runName = __ENV.RUN_NAME
const workloadDuration = __ENV.WORKLOAD_DURATION
// GITALY_TOKEN is the chart-managed shared auth secret. When set, every
// gRPC call attaches a v2 HMAC bearer in the `authorization` metadata
// matching gitalyauth.RPCCredentialsV2 in upstream Gitaly:
//
//   authorization: Bearer v2.<hex(hmac_sha256(token, ts))>.<ts>
//
// where ts is the current unix timestamp as a decimal string. The format
// string upstream is `v2.%x.%s` (signature first, then timestamp); the
// server-side window is +/- 30s so we regenerate per call rather than
// per VU. When GITALY_TOKEN is empty (e.g. the VM-based flow that runs
// against a self-built Gitaly with auth disabled), no metadata is sent,
// preserving the previous behavior.
const gitalyToken = __ENV.GITALY_TOKEN || ''

function v2AuthMetadata () {
  if (!gitalyToken) return undefined
  const ts = Math.floor(Date.now() / 1000).toString()
  const sig = crypto.hmac('sha256', gitalyToken, ts, 'hex')
  return { authorization: `Bearer v2.${sig}.${ts}` }
}

// callParams builds the `params` arg accepted by client.invoke() and the
// Stream constructor. Returns an empty object when auth is disabled so
// callers can spread additional params later without a null check.
function callParams (rpc) {
  const params = {}
  const md = v2AuthMetadata()
  if (md) params.metadata = md
  // Tag the call's native grpc_* metrics (e.g. grpc_streams) with the RPC
  // name so those break down per RPC in the k6 summary.
  if (rpc) params.tags = { rpc }
  return params
}


// optionsStatic returns a test scenario where constant load is offered to Gitaly
const optionsStatic = () => {
  const SCENARIO_DEFAULTS = {
    executor: 'constant-arrival-rate',
    duration: workloadDuration,
    timeUnit: '1s',
    gracefulStop: '0s',
    preAllocatedVUs: 40
  }

  return {
    scenarios: {
      findCommit:         { ...SCENARIO_DEFAULTS, rate: 90, exec: 'findCommit' },
      listCommitsByOid:   { ...SCENARIO_DEFAULTS, rate: 90, exec: 'listCommitsByOid' },
      getBlobs:           { ...SCENARIO_DEFAULTS, rate: 90, exec: 'getBlobs' },
      getTreeEntries:     { ...SCENARIO_DEFAULTS, rate: 90, exec: 'getTreeEntries' },
      treeEntry:          { ...SCENARIO_DEFAULTS, rate: 40, exec: 'treeEntry' },
      listAllCommits:     { ...SCENARIO_DEFAULTS, rate: 1, exec: 'listAllCommits' },
      writeAndDeleteRefs: { ...SCENARIO_DEFAULTS, rate: 1, exec: 'writeAndDeleteRefs' },
      userCommitFiles:    { ...SCENARIO_DEFAULTS, rate: 2, exec: 'userCommitFiles' },
      userMergeBranch:    { ...SCENARIO_DEFAULTS, rate: 1, exec: 'userMergeBranch' },
    },
    setupTimeout: '5m'
  }
}

// optionsRamping returns a test scenario where a ramping workload is offered to Gitaly
const optionsRamping = () => {
  const SCENARIO_DEFAULTS = {
    executor: 'ramping-arrival-rate',
    timeUnit: '1s',
    preAllocatedVUs: 40
  }

  const stages_read = [{target: 50, duration: '20s'}, {target: 100, duration: '10s'}, {target: 200, duration: '20s'}, {target: 50, duration: '10s'}]
  const stages_write = [{target: 25, duration: '20s'}, {target: 50, duration: '10s'}, {target: 100, duration: '20s'}, {target: 25, duration: '10s'}]

  return {
    scenarios: {
      findCommit: {
        ...SCENARIO_DEFAULTS,
        stages: stages_read,
        exec: 'findCommit'
      },
      getBlobs: {
        ...SCENARIO_DEFAULTS,
        stages: stages_read,
        exec: 'getBlobs'
      },
      getTreeEntries: {
        ...SCENARIO_DEFAULTS,
        stages: stages_read,
        exec: 'getTreeEntries'
      },
      treeEntry: {
        ...SCENARIO_DEFAULTS,
        stages: stages_read,
        exec: 'treeEntry'
      },
      listCommitsByOid: {
        ...SCENARIO_DEFAULTS,
        stages: stages_read,
        exec: 'listCommitsByOid'
      },
      writeAndDeleteRefs: {
        ...SCENARIO_DEFAULTS,
        stages: stages_write,
        exec: 'writeAndDeleteRefs'
      },
      userCommitFiles: {
        ...SCENARIO_DEFAULTS,
        stages: stages_write,
        exec: 'userCommitFiles'
      },
      userMergeBranch: {
        ...SCENARIO_DEFAULTS,
        stages: stages_write,
        exec: 'userMergeBranch'
      },
    },
    setupTimeout: '5m'
  }

}

export const options = optionsStatic()

const repos = JSON.parse(open("/opt/benchmark-gitaly/repositories.json"));

const selectTestRepo = () => {
  const active = repos.filter(r => r.include_in_test);
  const repo = active[Math.floor(Math.random() * active.length)];

  return {
    repository: {
      storageName: 'default',
      // Prefer disk_path when present (in-cluster Rails-managed hashed
      // storage); fall back to name for the VM flow's flat layout.
      relativePath: repo.disk_path || repo.name,
      glRepository: repo.name,                // irrelevant but mandatory
      glProjectPath: `foo/bar/${repo.name}`,  // irrelevant but mandatory
    },
    commit: repo.testdata.commits[Math.floor(Math.random() * repo.testdata.commits.length)],
    ref: repo.testdata.refs[Math.floor(Math.random() * repo.testdata.refs.length)],
    file: repo.testdata.files[Math.floor(Math.random() * repo.testdata.files.length)],
    directory: repo.testdata.directories[Math.floor(Math.random() * repo.testdata.directories.length)],
  }
}

const generateRandom = () => Math.random().toString(36).substring(2, 15) + Math.random().toString(23).substring(2, 5)

export function setup () {
  const setupCompletionSentinel = `/tmp/${runName}-setup-complete`
  // Signal to Ansible that setup is complete, in a very hacky way.
  exec.command('touch', [setupCompletionSentinel])

  return {
    setupCompletionSentinel
  }
}

const teardownClient = new Client()
teardownClient.load([gitalyProtoDir], 'ref.proto')

export function teardown (context) {
  console.log('Teardown: cleaning up benchmark branches...')
  const testRepos = repos.filter(r => r.include_in_test)
  const totalRepos = testRepos.length

  let currentRepo = 0
  teardownClient.connect(gitalyAddress, {
    plaintext: true
  })

  for (const repo of testRepos) {
    const repository = {
      storageName: 'default',
      relativePath: repo.disk_path || repo.name,
      glRepository: repo.name,
      glProjectPath: `foo/bar/${repo.name}`,
    }

    const stream = new Stream(teardownClient, 'gitaly.RefService/FindLocalBranches', callParams())
    const branchesToDelete = []

    stream.on('data', data => {
      if (data.localBranches) {
        for (const branch of data.localBranches) {
          const branchName = encoding.b64decode(branch.name, 'std', 's')
          if (branchName.startsWith('refs/heads/benchmark-')) {
            branchesToDelete.push(branchName)
          }
        }
      }
    })

    stream.on('end', function () {
      currentRepo++
      if (branchesToDelete.length > 0) {
        console.log(`Found ${branchesToDelete.length} branches to delete`)
        const BATCH_SIZE = 100
        const batches = []
        for (let i = 0; i < branchesToDelete.length; i += BATCH_SIZE) {
          batches.push(branchesToDelete.slice(i, i + BATCH_SIZE))
        }

        for (let i = 0; i < batches.length; i++) {
          const deleteReq = {
            repository: repository,
            refs: batches[i].map(name => encoding.b64encode(name))
          }

          const deleteRes = teardownClient.invoke('gitaly.RefService/DeleteRefs', deleteReq, callParams())
          check(deleteRes, {
            'DeleteRefs - StatusOK': r => r && r.status === StatusOK
          })
        }
        console.log(`Completed ${currentRepo} of ${totalRepos} repositories`)
        if (currentRepo === totalRepos) {
          console.log('Teardown: all repositories cleaned')
          teardownClient.close()
        }

      } else {
        console.log(`No benchmark branches found`)
      }
    })

    stream.on('error', function(err) {
      console.error(`Error cleaning ${repo.name}:`, err)
    })

    stream.write({ repository: repository })
  }

  exec.command('rm', [context.setupCompletionSentinel])
}

const client = new Client()
// k6 provides no easy way to list directory contents.
client.load([gitalyProtoDir], 'commit.proto', 'blob.proto', 'ref.proto', 'repository.proto', 'operations.proto')

export function findCommit () {
  client.connect(gitalyAddress, {
    plaintext: true
  })

  const testRepo = selectTestRepo();
  const req = {
    repository: testRepo.repository,
    revision: encoding.b64encode(testRepo.commit)
  }

  const res = client.invoke('gitaly.CommitService/FindCommit', req, callParams('FindCommit'))
  check(res, {
    'FindCommit - StatusOK': r => r && r.status === StatusOK
  })

  client.close()
}

export function getBlobs () {
  client.connect(gitalyAddress, {
    plaintext: true
  })

  const testRepo = selectTestRepo();
  const req = {
    repository: testRepo.repository,
    revision_paths: [
      {
        // Gitaly's GetBlobsRequest.RevisionPath.revision is a `bytes` field,
        // so xk6-grpc requires it to be base64-encoded just like .path below.
        // Sending the raw hex SHA causes Gitaly to lookup against garbage
        // bytes and return NotFound, which the check() then flags as failed.
        revision: encoding.b64encode(testRepo.commit),
        path: encoding.b64encode(testRepo.file)
      }
    ],
    limit: -1
  }

  const stream = new Stream(client, 'gitaly.BlobService/GetBlobs', callParams('GetBlobs'))
  stream.on('data', data => {
    check(data, {
      'GetBlobs - data present in response': r => r && r.data
    })
  })

  stream.on('end', function () {
    client.close()
  })

  stream.on('error', function(err) {
    console.error(err)
  })

  stream.write(req)
}

export function listAllCommits () {
  client.connect(gitalyAddress, {
    plaintext: true
  })

  const testRepo = selectTestRepo();
  const req = {
    repository: testRepo.repository,
  }

  const stream = new Stream(client, 'gitaly.CommitService/ListAllCommits', callParams('ListAllCommits'))
  stream.on('data', data => {
    check(data, {
      'ListAllCommits - data present in response': r => r && r.data
    })
  })

  stream.on('end', function () {
    client.close()
  })

  stream.on('error', function(err) {
    console.error(err)
  })

  stream.write(req)
}

export function getTreeEntries () {
  client.connect(gitalyAddress, {
    plaintext: true
  })

  const testRepo = selectTestRepo();
  const req = {
    repository: testRepo.repository,
    revision: encoding.b64encode(testRepo.commit),
    path: encoding.b64encode(testRepo.directory)
  }

  const stream = new Stream(client, 'gitaly.CommitService/GetTreeEntries', callParams('GetTreeEntries'))
  stream.on('data', data => {
    check(data, {
      'GetTreeEntries - entries present in response': r => r && r.entries
    })
  })

  stream.on('end', function () {
    client.close()
  })

  stream.on('error', function(err) {
    console.error(err)
  })

  stream.write(req)
}

export function treeEntry () {
  client.connect(gitalyAddress, {
    plaintext: true
  })

  const testRepo = selectTestRepo();
  const req = {
    repository: testRepo.repository,
    revision: encoding.b64encode(testRepo.ref),
    path: encoding.b64encode(testRepo.file)
  }

  const stream = new Stream(client, 'gitaly.CommitService/TreeEntry', callParams('TreeEntry'))
  stream.on('data', data => {
    check(data, {
      'TreeEntry - data present in response': r => r && r.data
    })
  })

  stream.on('end', function () {
    client.close()
  })

  stream.on('error', function(err) {
    console.error(err)
  })

  stream.write(req)
}

export function listCommitsByOid () {
  client.connect(gitalyAddress, {
    plaintext: true
  })

  const testRepo = selectTestRepo();
  const req = {
    repository: testRepo.repository,
    oid: [testRepo.commit]
  }

  const stream = new Stream(client, 'gitaly.CommitService/ListCommitsByOid', callParams('ListCommitsByOid'))
  stream.on('data', data => {
    check(data, {
      'ListCommitsByOid - commits present in response': r => r && r.commits
    })
  })

  stream.on('end', function () {
    client.close()
  })

  stream.on('error', function(err) {
    console.error(err)
  })

  stream.write(req)
}

export function writeAndDeleteRefs () {
  client.connect(gitalyAddress, {
    plaintext: true
  })

  const testRepo = selectTestRepo();
  const generatedRef = 'refs/test/' + generateRandom()

  const writeRefReq = {
    repository: testRepo.repository,
    ref: encoding.b64encode(generatedRef),
    revision: encoding.b64encode(testRepo.commit)
  }

  const writeRefRes = client.invoke('gitaly.RepositoryService/WriteRef', writeRefReq, callParams('WriteRef'))
  check(writeRefRes, {
    'WriteRef - StatusOK': r => r && r.status === StatusOK
  })

  const deleteRefsReq = {
    repository: testRepo.repository,
    refs: [encoding.b64encode(generatedRef)]
  }

  const deleteRefsRes = client.invoke('gitaly.RefService/DeleteRefs', deleteRefsReq, callParams('DeleteRefs'))
  check(deleteRefsRes, {
    'DeleteRefs - StatusOK': r => r && r.status === StatusOK
  })

  client.close()
}

export function userCommitFiles () {
  client.connect(gitalyAddress, {
    plaintext: true
  })

  const testRepo = selectTestRepo();
  const branchName = 'benchmark-commit-' + generateRandom()
  const fileName = `benchmark-${generateRandom()}.txt`

  const stream = new Stream(client, 'gitaly.OperationService/UserCommitFiles', callParams('UserCommitFiles'))

  let responseReceived = false
  stream.on('data', data => {
    responseReceived = true
    check(data, {
      'UserCommitFiles - branch_update returned': r => r && r.branchUpdate
    })
  })

  stream.on('end', function () {
    check(responseReceived, {
      'UserCommitFiles - received response': r => r === true
    })
    client.close()
  })

  stream.on('error', function(err) {
    console.error('UserCommitFiles error:', err)
    client.close()
  })

  stream.write({
    header: {
      repository: testRepo.repository,
      user: {
        glId: 'user-1',
        name: encoding.b64encode('Benchmark User'),
        email: encoding.b64encode('benchmark@example.com'),
        glUsername: 'benchmark'
      },
      branchName: encoding.b64encode(branchName),
      startBranchName: encoding.b64encode('master'),
      commitMessage: encoding.b64encode('Benchmark commit')
    }
  })

  // action header
  stream.write({
    action: {
      header: {
        action: 'CREATE',
        filePath: encoding.b64encode(fileName),
        base64Content: false
      }
    }
  })

  // action content
  stream.write({
    action: {
      content: encoding.b64encode('Benchmark file content for testing')
    }
  })

  stream.end()
}

export function userMergeBranch () {
  client.connect(gitalyAddress, {
    plaintext: true
  })

  const testRepo = selectTestRepo();
  const sourceBranch = 'benchmark-source-' + generateRandom()
  const targetBranch = 'benchmark-target-' + generateRandom()

  // Create unique target branch from master to avoid race conditions
  const createTargetReq = {
    repository: testRepo.repository,
    ref: encoding.b64encode(`refs/heads/${targetBranch}`),
    revision: encoding.b64encode('master')
  }
  const writeRefRes = client.invoke('gitaly.RepositoryService/WriteRef', createTargetReq, callParams('WriteRef'))
  check(writeRefRes, {
    'WriteRef - StatusOK': r => r && r.status === StatusOK
  })

  // Create a new commit with master as parent
  const commitStream = new Stream(client, 'gitaly.OperationService/UserCommitFiles', callParams('UserCommitFiles'))

  let newCommitId = null

  commitStream.on('data', data => {
    if (data.branchUpdate) {
      newCommitId = data.branchUpdate.commitId
    }
  })

  commitStream.on('end', function () {
    const mergeStream = new Stream(client, 'gitaly.OperationService/UserMergeBranch', callParams('UserMergeBranch'))

    let messagesReceived = 0

    mergeStream.on('data', data => {
      messagesReceived++
      if (messagesReceived === 1) {
        check(data, {
          'UserMergeBranch - commit_id returned': r => r && r.commitId
        })
        mergeStream.write({ apply: true })
      } else {
        check(data, {
          'UserMergeBranch - branch_update returned': r => r && r.branchUpdate
        })
      }
    })

    mergeStream.on('end', function () {
      recordRpc('UserMergeBranch', mergeStart)
      check(messagesReceived, {
        'UserMergeBranch - received both responses': r => r === 2
      })
      client.close()
    })

    mergeStream.on('error', function(err) {
      console.error('UserMergeBranch error:', err)
      client.close()
    })

    mergeStream.write({
      repository: testRepo.repository,
      user: {
        glId: 'user-1',
        name: encoding.b64encode('Benchmark User'),
        email: encoding.b64encode('benchmark@example.com'),
        glUsername: 'benchmark'
      },
      commitId: newCommitId,
      branch: encoding.b64encode(targetBranch),
      message: encoding.b64encode('Benchmark merge')
    })
  })

  commitStream.on('error', function(err) {
    console.error('UserCommitFiles error:', err)
    client.close()
  })

  // Create commit with master as parent
  commitStream.write({
    header: {
      repository: testRepo.repository,
      user: {
        glId: 'user-1',
        name: encoding.b64encode('Benchmark User'),
        email: encoding.b64encode('benchmark@example.com'),
        glUsername: 'benchmark'
      },
      branchName: encoding.b64encode(sourceBranch),
      startBranchName: encoding.b64encode('master'),
      commitMessage: encoding.b64encode('Benchmark commit for merge')
    }
  })

  commitStream.write({
    action: {
      header: {
        action: 'CREATE',
        filePath: encoding.b64encode(`benchmark-${generateRandom()}.txt`),
        base64Content: false
      }
    }
  })

  commitStream.write({
    action: {
      content: encoding.b64encode('Benchmark content')
    }
  })

  commitStream.end()
}
