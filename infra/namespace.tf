resource "kubernetes_namespace_v1" "evals" {
  metadata {
    name = var.namespace

    # The API server refuses every pod that asks for more than the strictest profile allows.
    labels = {
      "pod-security.kubernetes.io/enforce"         = "restricted"
      "pod-security.kubernetes.io/enforce-version" = "latest"
    }
  }
}

# No rule allows anything, so nothing goes in or out, not even DNS.
resource "kubernetes_network_policy_v1" "deny_all" {
  metadata {
    name      = "deny-all"
    namespace = kubernetes_namespace_v1.evals.metadata[0].name
  }

  spec {
    pod_selector {}
    policy_types = ["Ingress", "Egress"]
  }
}

resource "kubernetes_resource_quota_v1" "evals" {
  metadata {
    name      = "evals"
    namespace = kubernetes_namespace_v1.evals.metadata[0].name
  }

  spec {
    hard = {
      "pods"            = var.max_pods
      "limits.cpu"      = var.max_cpu
      "limits.memory"   = var.max_memory
      "requests.cpu"    = var.max_cpu
      "requests.memory" = var.max_memory
      # These have no use here.
      "services"               = 0
      "persistentvolumeclaims" = 0
    }
  }
}

# The largest container that the namespace takes. The runner always sets limits; the defaults are for pods that
# somebody starts by hand.
resource "kubernetes_limit_range_v1" "evals" {
  metadata {
    name      = "evals"
    namespace = kubernetes_namespace_v1.evals.metadata[0].name
  }

  spec {
    limit {
      type            = "Container"
      default         = { cpu = "500m", memory = "128Mi" }
      default_request = { cpu = "500m", memory = "128Mi" }
      max             = { cpu = "2", memory = "2Gi" }
    }
  }
}
