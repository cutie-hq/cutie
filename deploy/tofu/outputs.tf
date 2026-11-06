output "public_ip" {
  value = aws_eip.qt.public_ip
}

output "backup_bucket" {
  value = aws_s3_bucket.backups.bucket
}

output "instance_id" {
  description = "Use SSM Session Manager to reach the host (no SSH port is open)."
  value       = aws_instance.qt.id
}
