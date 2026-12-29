# The identity of the runner. It can do what the runner needs, in this namespace only.
resource "kubernetes_service_account_v1" "runner" {
  metadata {
    name      = "eval-runner"
    namespace = kubernetes_namespace_v1.evals.metadata[0].name
  }
  automount_service_account_token = false
}

resource "kubernetes_role_v1" "runner" {
  metadata {
    name      = "eval-runner"
    namespace = kubernetes_namespace_v1.evals.metadata[0].name
  }

  rule {
    api_groups = ["batch"]
    resources  = ["jobs"]
    verbs      = ["create", "list", "patch", "delete"]
  }
  rule {
    api_groups = [""]
    resources  = ["configmaps"]
    verbs      = ["create", "list"]
  }
  rule {
    api_groups = [""]
    resources  = ["pods"]
    verbs      = ["list", "watch"]
  }
  rule {
    api_groups = [""]
    resources  = ["pods/log"]
    verbs      = ["get"]
  }
}

resource "kubernetes_role_binding_v1" "runner" {
  metadata {
    name      = "eval-runner"
    namespace = kubernetes_namespace_v1.evals.metadata[0].name
  }

  role_ref {
    api_group = "rbac.authorization.k8s.io"
    kind      = "Role"
    name      = kubernetes_role_v1.runner.metadata[0].name
  }
  subject {
    kind      = "ServiceAccount"
    name      = kubernetes_service_account_v1.runner.metadata[0].name
    namespace = kubernetes_namespace_v1.evals.metadata[0].name
  }
}
